import type { ApiSite } from '@/lib/config';
import { getConfig } from '@/lib/config';
import { phoneApi } from '@/lib/tvbox';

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
  return available.find(
    (site) =>
      !site.api?.startsWith(phoneApi) && site.api && site.api === retired.api
  );
}
