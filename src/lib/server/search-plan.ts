import { createHash } from 'crypto';

import type { AdminConfig } from '@/lib/admin.types';
import type { ApiSite } from '@/lib/config';
import { BoxParseRule, phoneApi, PhoneSpider } from '@/lib/tvbox';
import { yellowWords } from '@/lib/yellow';
import { serverPluginKeys } from './box-runtime';

// Only share public CMS paths and owner-approved phone plugins. The caller
// filters site keys by account and device capability before building the plan.
export function mobileSources(
  sites: ApiSite[],
  config: AdminConfig,
  scripts = false,
  devicePins = false,
  full = false,
  dottedKeys = false
) {
  const runtimes = serverPluginKeys();
  const ads = new Set(config.ClientAdSourceApis || []);
  const weights = new Map(
    config.SourceConfig.map((s) => [s.key, s.weight ?? 0])
  );
  const approved = new Map<string, PhoneSpider>();
  const parsesByKey = new Map<string, BoxParseRule[]>();
  for (const sub of config.TVBoxSubscriptions || []) {
    const keys = new Set(sub.keys);
    for (const [key, pin] of Object.entries(sub.android || {}))
      if (keys.has(key)) approved.set(key, pin);
    if (sub.parses?.length)
      keys.forEach((key) => parsesByKey.set(key, sub.parses!));
  }
  const sources = sites
    .flatMap<{
      key: string;
      name: string;
      api: string;
      weight: number;
      plugin?: PhoneSpider;
      parses?: BoxParseRule[];
    }>((site) => {
      if (
        (!/^[\w-]{1,64}$/.test(site.key) &&
          !(
            dottedKeys &&
            site.key.length <= 64 &&
            /^[\w-]+(?:\.[\w-]+)+$/.test(site.key)
          )) ||
        site.proxyMode ||
        site.detail ||
        ads.has(site.key)
      )
        return [];
      if (
        site.api === phoneApi + site.key &&
        /^tb_(jar|drpy|js)_[a-f0-9]{20}$/.test(site.key)
      ) {
        const plugin = approved.get(site.key);
        if (
          runtimes.has(site.key) ||
          !plugin ||
          (plugin.devicePin && !devicePins) ||
          config.SpecialSourceApis?.includes(site.key) ||
          (plugin.engine && !scripts) ||
          !site.key.startsWith('tb_' + (plugin.engine || 'jar') + '_')
        )
          return [];
        return [
          {
            key: site.key,
            name: site.name,
            api: '',
            plugin,
            weight: weights.get(site.key) || 0,
            ...(parsesByKey.has(site.key)
              ? { parses: parsesByKey.get(site.key) }
              : {}),
          },
        ];
      }
      if (
        site.key.startsWith('tb_') &&
        !/^tb_(cms|xml)_[a-f0-9]{20}$/.test(site.key)
      )
        return [];
      if (
        !/^https:\/\/[a-z0-9.-]+\/api(?:\.php)?\/provide\/vod\/?$/i.test(
          site.api
        )
      )
        return [];
      const host = new URL(site.api).hostname;
      if (
        !/^[a-z0-9.-]+\.[a-z]{2,}$/i.test(host) ||
        /\.(local|localhost|internal|lan|invalid)$/i.test(host)
      )
        return [];
      return [
        {
          key: site.key,
          name: site.name,
          api: site.api,
          weight: weights.get(site.key) || 0,
          ...(parsesByKey.has(site.key)
            ? { parses: parsesByKey.get(site.key) }
            : {}),
        },
      ];
    })
    .sort(
      (a, b) => b.weight - a.weight || Number(!!b.plugin) - Number(!!a.plugin)
    );
  return {
    sources: full ? sources : sources.slice(0, 24),
    blocked: config.SiteConfig.DisableYellowFilter ? [] : yellowWords,
    pages: Math.min(
      3,
      Math.max(1, config.SiteConfig.SearchDownstreamMaxPage || 1)
    ),
  };
}

// Both discovery endpoints negotiate the same plan. Older apps reject >24 rows.
export function mobilePlan(
  sites: ApiSite[],
  config: AdminConfig,
  params: URLSearchParams
) {
  const full = params.get('plan') === '2';
  const plan = mobileSources(
    sites,
    config,
    params.get('js') === '1',
    params.get('devicePin') === '1',
    full,
    full && params.get('dottedKeys') === '1'
  );
  const total = plan.sources.length;
  const server = !total || total !== sites.length;
  if (!full) return { version: 1, ...plan, server };
  const runtimes = serverPluginKeys();
  // Account filtering has already happened. Publish only the exact keys this
  // user can resolve; an arbitrary tb_ prefix must not enable a remote retry.
  const serverPlugins = sites
    .filter(
      (s) => runtimes.has(s.key) && !config.SpecialSourceApis?.includes(s.key)
    )
    .map((s) => s.key);
  const pageSize = 256;
  const offset = Number(params.get('offset') || 0);
  const start = Number.isSafeInteger(offset) && offset >= 0 ? offset : 0;
  // A permission or configuration change between pages invalidates the snapshot.
  const revision = createHash('sha256')
    .update(JSON.stringify({ plan, server, serverPlugins }))
    .digest('hex');
  const unchanged = start === 0 && params.get('known') === revision;
  const page = unchanged ? [] : plan.sources.slice(start, start + pageSize);
  const blocks: string[] = [];
  const tailBlocks: string[] = [];
  const sources: typeof page = [];
  // New clients advertise only the fingerprints of the previous page's
  // 16-row blocks. Always calculate them from the current authorized list.
  if (params.get('delta') === '1') {
    const known = (params.get('blocks') || '').split(',', 16);
    // On revalidation, let an updated client skip unchanged later pages.
    const includeTail =
      !unchanged &&
      start === 0 &&
      params.has('known') &&
      params.get('manifest') === '1';
    const rows = includeTail ? plan.sources : page;
    for (let i = 0; i < rows.length; i += 16) {
      const block = rows.slice(i, i + 16);
      const hash = createHash('sha256')
        .update(JSON.stringify(block))
        .digest('hex');
      if (i >= pageSize) {
        tailBlocks.push(hash);
        continue;
      }
      if (known[blocks.length] !== hash) sources.push(...block);
      blocks.push(hash);
    }
  } else sources.push(...page);
  return {
    version: 2,
    ...plan,
    ...(serverPlugins.length ? { serverPlugins } : {}),
    server,
    total,
    revision,
    unchanged,
    ...(blocks.length ? { blocks } : {}),
    ...(tailBlocks.length ? { tailBlocks } : {}),
    sources,
  };
}

// Always partition the already permission-filtered list. A client never
// supplies an endpoint. A retry can only narrow the list, never expand it.
export function remoteSearch(
  sites: ApiSite[],
  params: URLSearchParams,
  config?: AdminConfig
) {
  const only = params.get('retryLocal');
  const omit = params.get('local');
  if (params.get('special') === '1') return { sites };
  // Avoid sending thousands of keys in a URL. Only public CMS endpoints are
  // delegated here: the remote search routes never include phone-only sites.
  if (!only && config && params.get('directPlan') === '2') {
    const local = new Set(
      mobileSources(
        sites,
        config,
        false,
        false,
        true,
        params.get('dottedKeys') === '1'
      ).sources.map((site) => site.key)
    );
    return { sites: sites.filter((site) => !local.has(site.key)) };
  }
  if (!only && !omit) return { sites };
  const keys = new Set((only || omit || '').split(',').slice(0, 24));
  return {
    sites: sites.filter((site) => keys.has(site.key) === Boolean(only)),
  };
}

// Immediately release the deadline timer when a source finishes.
export async function searchDeadline<T>(operation: Promise<T>): Promise<T> {
  let timer: ReturnType<typeof setTimeout> | undefined;
  const timeout = new Promise<never>((_, reject) => {
    timer = setTimeout(() => reject(new Error('搜索超时')), 20000);
  });
  try {
    return await Promise.race([operation, timeout]);
  } finally {
    clearTimeout(timer);
  }
}
