import { ApiSite, getAvailableApiSites } from '@/lib/config';
import { isDuanjuTypeName } from '@/lib/duanju.client';
import { kindOf } from '@/lib/server/box-config';
import { boxCategories, boxPage, boxVideos } from '@/lib/server/box-vod';

export { isDuanjuTypeName };

export interface DuanjuSource extends ApiSite {
  typeId: string;
  typeName: string;
}

export async function dramaVideos(
  site: DuanjuSource,
  category: string,
  page: number
) {
  const data = await boxPage(site, 'category', category, page);
  // Many T4 and plugin listings include only a detail ID. Resolve episodes on selection.
  return {
    page,
    pagecount: data.pageCount,
    total: data.total,
    results: boxVideos(site, data.list),
  };
}

export async function getDuanjuSources(
  username: string
): Promise<DuanjuSource[]> {
  // Check membership on every call. Only the categories for the same TVBox endpoint are cached.
  const sites = (await getAvailableApiSites(username)).filter((site) =>
    kindOf(site)
  );
  const rows = await Promise.all(
    sites.map(async (site) => {
      try {
        const category = (await boxCategories(site, 5000)).find((item) =>
          isDuanjuTypeName(item.name)
        );
        return category
          ? [{ ...site, typeId: category.id, typeName: category.name }]
          : [];
      } catch {
        return [];
      }
    })
  );
  return rows.flat();
}
