import type { AdminConfig } from '@/lib/admin.types';
import type { ApiSite } from '@/lib/config';
import { phoneApi, PhoneSpider } from '@/lib/tvbox';
import { yellowWords } from '@/lib/yellow';

// Only share public CMS paths and owner-approved phone plugins. The caller
// filters site keys by account and device capability before building the plan.
export function mobileSources(
  sites: ApiSite[],
  config: AdminConfig,
  scripts = false
) {
  const ads = new Set(config.ClientAdSourceApis || []);
  const weights = new Map(
    config.SourceConfig.map((s) => [s.key, s.weight ?? 0])
  );
  const approved = new Map<string, PhoneSpider>();
  for (const sub of config.TVBoxSubscriptions || []) {
    for (const [key, pin] of Object.entries(sub.android || {}))
      if (sub.keys.includes(key)) approved.set(key, pin);
  }
  const sources = sites
    .flatMap<{
      key: string;
      name: string;
      api: string;
      weight: number;
      plugin?: PhoneSpider;
    }>((site) => {
      if (
        !/^[\w-]{1,64}$/.test(site.key) ||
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
          !plugin ||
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
        },
      ];
    })
    .sort(
      (a, b) => b.weight - a.weight || Number(!!b.plugin) - Number(!!a.plugin)
    )
    .slice(0, 24);
  return {
    sources,
    blocked: config.SiteConfig.DisableYellowFilter ? [] : yellowWords,
    pages: Math.min(
      3,
      Math.max(1, config.SiteConfig.SearchDownstreamMaxPage || 1)
    ),
  };
}

// Always partition the already permission-filtered list. A client never
// supplies an endpoint. A retry can only narrow the list, never expand it.
export function remoteSearch(sites: ApiSite[], params: URLSearchParams) {
  const only = params.get('retryLocal');
  const omit = params.get('local');
  if (params.get('special') === '1' || (!only && !omit)) return { sites };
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
