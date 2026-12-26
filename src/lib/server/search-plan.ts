import type { AdminConfig } from '@/lib/admin.types';
import type { ApiSite } from '@/lib/config';
import { yellowWords } from '@/lib/yellow';

// Only standard, credential-free CMS paths can leave the server. Enforce the
// same shape on Android, even when the user connects to a different site.
export function mobileSources(sites: ApiSite[], config: AdminConfig) {
  const ads = new Set(config.ClientAdSourceApis || []);
  const weights = new Map(
    config.SourceConfig.map((s) => [s.key, s.weight ?? 0])
  );
  const sources = sites
    .flatMap((site) => {
      if (
        !/^[\w-]{1,64}$/.test(site.key) ||
        site.proxyMode ||
        site.detail ||
        ads.has(site.key)
      )
        return [];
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
    .sort((a, b) => b.weight - a.weight)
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
  if (params.get('special') === '1' || (!only && !omit))
    return { sites, scripts: true };
  const keys = new Set((only || omit || '').split(',').slice(0, 24));
  return {
    sites: sites.filter((site) => keys.has(site.key) === Boolean(only)),
    scripts: !only,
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
