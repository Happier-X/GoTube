import { ApiSite, getConfig } from '@/lib/config';
import { boxDetail, boxPage, boxVideos } from '@/lib/server/box-vod';

export const getDetailFromApi = boxDetail;
export const getDetailFromApiV2 = boxDetail;

export async function searchFromApi(
  site: ApiSite,
  query: string,
  refresh = false
) {
  const first = await boxPage(site, 'search', query, 1, refresh);
  const results = boxVideos(site, first.list);
  if (first.pageCount < 2) return results;
  const limit = (await getConfig()).SiteConfig.SearchDownstreamMaxPage;
  const count = Math.min(
    first.pageCount,
    Math.max(1, Math.floor(limit) || 1),
    10
  );
  const pages = await Promise.all(
    Array.from({ length: count - 1 }, async (_, i) => {
      try {
        const page = await boxPage(site, 'search', query, i + 2, refresh);
        return boxVideos(site, page.list);
      } catch {
        return [];
      }
    })
  );
  return results.concat(...pages);
}
