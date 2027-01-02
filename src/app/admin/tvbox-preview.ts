import type {
  BoxPreview,
  BoxRow,
  BoxSubscription,
  PhoneApproval,
  PhoneInspection,
} from '@/lib/tvbox';

export type Preview = BoxPreview & {
  version: string;
  inspections?: Record<string, PhoneInspection>;
  pending?: string[];
};

export function groupPlugins(rows: BoxRow[]) {
  const groups = new Map<string, BoxRow[]>();
  for (const row of rows) {
    if (!row.phone) continue;
    const group = groups.get(row.phone.jar) || [];
    group.push(row);
    groups.set(row.phone.jar, group);
  }
  return groups;
}

export function needsNativeLoader(row: BoxRow, inspection?: PhoneInspection) {
  return !!(
    inspection &&
    'sha256' in inspection &&
    inspection.nativeGuard &&
    row.kind === 'jar' &&
    row.phone?.spider.endsWith('Guard')
  );
}

export function suggestedHosts(rows: BoxRow[], inspection?: PhoneInspection) {
  const hosts = new Set<string>(
    inspection && 'sha256' in inspection ? inspection.suggestedHosts : []
  );
  for (const row of rows) {
    for (const raw of row.phone?.ext.match(/https:\/\/[^\s"'<>\\]+/gi) || []) {
      try {
        const url = new URL(raw);
        if (
          !url.port &&
          !url.username &&
          !url.password &&
          /^[a-z0-9.-]{1,245}\.[a-z]{2,}$/.test(url.hostname) &&
          !url.hostname.includes('..') &&
          !/[.](local|internal|localhost)$/.test(url.hostname)
        )
          hosts.add(url.hostname);
        if (hosts.size >= 12) return Array.from(hosts).slice(0, 12);
      } catch {
        continue;
      }
    }
  }
  return Array.from(hosts).slice(0, 12);
}

// Partial restoration is local UI state. The import request only carries
// the selected row keys and the digest and hosts for each selected plugin.
export type PluginSelection = PhoneApproval & { restoredKeys?: Set<string> };

export function permitsRow(pin: PluginSelection | undefined, key: string) {
  return !!pin && (!pin.restoredKeys || pin.restoredKeys.has(key));
}

// A digest alone must not grant a different class, site, or initialization data access.
export function savedApproval(
  group: BoxRow[],
  inspection?: PhoneInspection,
  saved?: BoxSubscription
) {
  if (!saved?.android || !inspection || !('sha256' in inspection)) return;
  let restored: PhoneApproval | undefined;
  const restoredKeys = new Set<string>();
  for (const row of group) {
    const prior = saved.android[row.key];
    const rule = row.phone;
    if (
      !rule ||
      !prior ||
      !saved.keys.includes(row.key) ||
      prior.sha256 !== inspection.sha256 ||
      prior.engine !== rule.engine ||
      prior.jar !== rule.jar ||
      prior.spider !== rule.spider ||
      prior.siteKey !== rule.siteKey ||
      prior.ext !== rule.ext
    )
      continue;
    if (restored && restored.hosts.join(',') !== prior.hosts.join(',')) return;
    restoredKeys.add(row.key);
    restored = { sha256: prior.sha256, hosts: prior.hosts };
  }
  if (!restored) return;
  return restoredKeys.size === group.length
    ? restored
    : { ...restored, restoredKeys };
}

// Propose defaults only for a new subscription. A changed or previously
// excluded plugin on an existing subscription needs a fresh decision.
export function initialPin(
  group: BoxRow[],
  inspection?: PhoneInspection,
  saved?: BoxSubscription
): PluginSelection | undefined {
  if (saved) return savedApproval(group, inspection, saved);
  if (group.every((row) => needsNativeLoader(row, inspection))) return;
  return verifiedPin(group, inspection);
}

export function verifiedPin(group: BoxRow[], inspection?: PhoneInspection) {
  if (
    !inspection ||
    !('sha256' in inspection) ||
    !/^[a-f0-9]{64}$/.test(inspection.sha256)
  )
    return;
  return {
    sha256: inspection.sha256,
    hosts: suggestedHosts(group, inspection),
  };
}

export async function readPreview(response: Response) {
  if (
    !response.headers
      ?.get('content-type')
      ?.startsWith('application/x-ndjson') ||
    !response.body
  )
    return { snapshot: (await response.json()) as Preview };

  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = '';
  async function nextLine() {
    for (;;) {
      const end = buffer.indexOf('\n');
      if (end !== -1) {
        const line = buffer.slice(0, end);
        buffer = buffer.slice(end + 1);
        return JSON.parse(line);
      }
      const { value, done } = await reader.read();
      if (done) throw new Error('预览连接中断，请重试');
      buffer += decoder.decode(value, { stream: true });
    }
  }
  const snapshot = (await nextLine()) as Preview;
  const pending = new Set(snapshot.pending);
  async function follow(
    onResult: (jar: string, inspection: PhoneInspection) => void
  ) {
    try {
      while (pending.size) {
        const { jar, inspection } = await nextLine();
        if (!inspection || !pending.delete(jar))
          throw new Error('插件识别结果异常');
        onResult(jar, inspection);
      }
    } catch {
      pending.forEach((jar) =>
        onResult(jar, { error: '连接中断，请重新识别' })
      );
    } finally {
      await reader.cancel().catch(() => undefined);
    }
  }
  return { snapshot, follow };
}
