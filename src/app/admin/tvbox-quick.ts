import type { BoxSubscription, PhoneApproval } from '@/lib/tvbox';

import {
  groupPlugins,
  needsNativeLoader,
  readPreview,
  suggestedHosts,
  verifiedPin,
} from './tvbox-preview';

export async function prepareSubscription(
  address: string,
  subs: BoxSubscription[],
  signal: AbortSignal,
  options: { name?: string; ua?: string } = {}
) {
  const input = address.trim();
  if (!input) throw new Error('请粘贴订阅链接或配置');
  const inline = /[\r\n]/.test(input) || !/^https?:\/\//i.test(input);
  const queue = [inline ? '' : input];
  const seen = new Set<string>();
  let problem = '没有找到可用片源，请检查订阅地址或使用手动设置。';
  // Bound traversal even when a multi-repository feed points back to itself.
  while (queue.length && seen.size < 8) {
    if (signal.aborted) throw new Error('已取消');
    const next = queue.shift();
    if (next === undefined || (!next && seen.size > 0)) continue;
    let url = '';
    if (next) {
      try {
        const target = new URL(next);
        if (!['http:', 'https:'].includes(target.protocol)) throw new Error();
        target.hash = '';
        url = target.href;
      } catch {
        throw new Error('请粘贴 HTTP 或 HTTPS 订阅链接，或完整的 TVBox 配置');
      }
    }
    const source = { url, ...options, ...(!url && { text: input }) };
    if (seen.has(url)) continue;
    seen.add(url);
    const existing = subs.find((s) => s.url === url);
    const response = await fetch('/api/admin/tvbox', {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/x-ndjson',
      },
      signal,
      body: JSON.stringify({ action: 'preview', ...source }),
    });
    if (!response.ok) {
      problem = (await response.json()).error || '无法读取订阅，请检查地址。';
      if (response.status === 400 && url) continue;
      throw new Error(problem);
    }
    const { snapshot, follow } = await readPreview(response);
    const inspections = { ...snapshot.inspections };
    await follow?.((jar, value) => {
      inspections[jar] = value;
    });
    if (signal.aborted) throw new Error('已取消');
    // Re-entering a saved URL can restore previously missed phone plugins.
    // Existing approvals, update preferences and regular source choices stay intact.
    const candidates = existing
      ? snapshot.rows.filter(
          (row) =>
            row.phone && !existing.keys.includes(row.reuse?.key ?? row.key)
        )
      : snapshot.rows;
    const pins = new Map<string, PhoneApproval>();
    groupPlugins(candidates).forEach((group, jar) => {
      const pin = verifiedPin(group, inspections[jar]);
      if (pin) pins.set(jar, pin);
      const result = inspections[jar];
      if (result && 'error' in result && result.retryOnDevice === true)
        pins.set(jar, {
          sha256: '',
          devicePin: true,
          hosts: suggestedHosts(group),
        });
    });
    const keys = candidates
      .filter((row) => (row.phone ? pins.has(row.phone.jar) : !row.reason))
      .map((row) => row.key);
    if (keys.length) {
      return {
        ...source,
        keys,
        auto: !!url && (existing?.auto ?? true),
        version: snapshot.version,
        pins: Object.fromEntries(pins),
        skipped: candidates.length - keys.length,
        guardCount: candidates.filter(
          (row) =>
            row.phone &&
            pins.has(row.phone.jar) &&
            needsNativeLoader(row, inspections[row.phone.jar])
        ).length,
      };
    }
    if (existing) throw new Error('该订阅已添加，没有可补充的手机片源。');
    for (const folder of snapshot.folders) queue.push(folder.url);
  }
  throw new Error(problem);
}

export type QuickSubscription = Awaited<ReturnType<typeof prepareSubscription>>;
