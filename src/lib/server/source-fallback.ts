import type { ApiSite } from '@/lib/config';
import { getConfig } from '@/lib/config';
import { phoneApi } from '@/lib/tvbox';

function normalizedApi(api: string): string {
  try {
    // URL lowercases the scheme and host and omits default HTTP(S) ports.
    const url = new URL(api);
    url.pathname = url.pathname.replace(/\/+$/, '');
    return url.href;
  } catch {
    return api;
  }
}

// A retired TVBox subscription key (or legacy key) can linger in playback history
// or phone caches. When the exact key is unavailable to this account, resolve to
// an active source that points at the same upstream API endpoint.
export async function findUsableSource(
  sourceCode: string,
  available: ApiSite[]
): Promise<ApiSite | undefined> {
  const exact = available.find((site) => site.key === sourceCode);
  if (exact) return exact;
  if (!available.length) return undefined;
  const config = await getConfig().catch(() => null);
  const retired =
    config?.SourceConfig.find((s) => s.key === sourceCode) || undefined;
  if (!retired?.api || retired.api.startsWith(phoneApi)) return undefined;
  const api = normalizedApi(retired.api);
  return available.find(
    (site) =>
      site.api &&
      !site.api.startsWith(phoneApi) &&
      normalizedApi(site.api) === api
  );
}
