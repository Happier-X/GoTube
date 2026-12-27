// Check the ZIP directory without extracting or executing untrusted code.
// The isolated Android runtime verifies the actual DEX bytes on each use.
export const MAX_PHONE_JAR_BYTES = 8 * 1024 * 1024;
export function checkPhoneJar(bytes: ArrayBuffer): void {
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
}
