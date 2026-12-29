// Check the ZIP directory without extracting or executing untrusted code.
// The isolated Android runtime verifies the actual DEX bytes on each use.
export const MAX_PHONE_JAR_BYTES = 8 * 1024 * 1024;
export function checkPhoneJar(bytes: ArrayBuffer) {
  const data = new DataView(bytes);
  const u16 = (pos: number) => data.getUint16(pos, true);
  const u32 = (pos: number) => data.getUint32(pos, true);
  const invalid = new Error('插件包损坏或格式不兼容，请选择原始 Android JAR');
  if (bytes.byteLength > MAX_PHONE_JAR_BYTES) throw new Error('插件超过 8 MiB');
  if (bytes.byteLength < 22 || u32(0) !== 0x04034b50) throw invalid;
  let end = bytes.byteLength - 22;
  const earliest = Math.max(0, end - 65535);
  while (
    end >= earliest &&
    (u32(end) !== 0x06054b50 || end + 22 + u16(end + 20) !== bytes.byteLength)
  )
    end--;
  if (end < earliest || u32(end + 4) !== 0) throw invalid;
  const entries = u16(end + 10);
  const start = u32(end + 16);
  if (
    entries > 512 ||
    entries !== u16(end + 8) ||
    start + u32(end + 12) !== end
  )
    throw invalid;
  const names = new Set<string>();
  const decoder = new TextDecoder();
  let total = 0;
  let offset = start;
  for (let i = 0; i < entries; i++) {
    if (offset + 46 > end || u32(offset) !== 0x02014b50) throw invalid;
    const length = u16(offset + 28);
    const next = offset + 46 + length + u16(offset + 30) + u16(offset + 32);
    const local = u32(offset + 42);
    const method = u16(offset + 10);
    if (
      next > end ||
      local + 30 > start ||
      u32(local) !== 0x04034b50 ||
      u16(local + 26) !== length ||
      method !== u16(local + 8) ||
      u16(offset + 8) & 1 ||
      u16(local + 6) & 1 ||
      (method !== 0 && method !== 8) ||
      local + 30 + length + u16(local + 28) + u32(offset + 20) > start
    )
      throw invalid;
    const name = decoder.decode(new Uint8Array(bytes, offset + 46, length));
    if (
      names.has(name) ||
      name.startsWith('/') ||
      name.includes('../') ||
      name !== decoder.decode(new Uint8Array(bytes, local + 30, length))
    )
      throw invalid;
    names.add(name);
    const size = u32(offset + 24);
    if (/^classes[0-9]*[.]dex$/.test(name) && size < 112) throw invalid;
    total += size;
    if (total > 24 * 1024 * 1024) throw new Error('插件解压后超过 24 MiB');
    offset = next;
  }
  if (offset !== end) throw invalid;
  if (!names.has('classes.dex'))
    throw new Error('缺少 classes.dex，请选择 Android 版插件');
  // A native library alone may be optional. Only flag packages that also
  // bundle a guarded payload, and let callers distinguish the affected rows.
  const files = Array.from(names);
  return {
    nativeGuard:
      files.some(
        (name) => name.startsWith('assets/') && name.endsWith('.guard')
      ) && files.some((name) => name.endsWith('.so')),
  };
}

// Inspection never evaluates code. Extract only domain suggestions for the
// owner to review. A rule cannot grant itself any network access.
export const MAX_PHONE_SCRIPT_BYTES = 1024 * 1024;
export function checkPhoneScript(bytes: ArrayBuffer) {
  if (bytes.byteLength > MAX_PHONE_SCRIPT_BYTES)
    throw new Error('脚本超过 1 MiB');
  let text: string;
  try {
    text = new TextDecoder('utf-8', { fatal: true }).decode(bytes).trim();
  } catch {
    throw new Error('脚本必须使用 UTF-8 编码');
  }
  if (
    !text ||
    text.startsWith('<') ||
    text.includes('\0') ||
    !/\b(?:rule|function|search|searchContent|__jsEvalReturn|export)\b/.test(
      text
    )
  )
    throw new Error('未找到兼容的 JS 规则');
  const domains = new Set<string>();
  for (const match of text.match(
    /https:\/\/[a-z0-9.-]+(?=[:/?#'"\s\x60]|$)/gi
  ) || []) {
    try {
      const host = new URL(match).hostname;
      if (
        /^[a-z0-9.-]{1,245}\.[a-z]{2,}$/.test(host) &&
        !/\.(local|localhost|internal)$/.test(host) &&
        !host.includes('..')
      )
        domains.add(host);
      if (domains.size >= 12) break;
    } catch {
      continue;
    }
  }
  return Array.from(domains);
}
