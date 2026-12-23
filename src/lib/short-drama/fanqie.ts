/* eslint-disable @typescript-eslint/no-explicit-any */

import type {
  ShortDramaDetail,
  ShortDramaEpisode,
  ShortDramaItem,
  ShortDramaPage,
} from './types';

const API_BASE = (process.env.FANQIE_API_URL || '').replace(/\/$/, '');
const API_TOKEN = process.env.FANQIE_API_TOKEN || '';

export const isConfigured = () => Boolean(API_BASE);

const request = async (path: string) => {
  if (!API_BASE) {
    throw new Error('番茄短剧源未配置，请设置 FANQIE_API_URL 与 FANQIE_API_TOKEN');
  }
  const response = await fetch(`${API_BASE}${path}`, {
    headers: API_TOKEN ? { Authorization: `Bearer ${API_TOKEN}` } : undefined,
    cache: 'no-store',
    signal: AbortSignal.timeout(20000),
  });
  if (!response.ok) {
    throw new Error(`番茄短剧接口请求失败（${response.status}）`);
  }
  return response.json();
};

const unwrap = (payload: any) => payload?.data ?? payload;

const pickValue = (object: any, keys: string[]) => {
  for (const key of keys) {
    const value = object?.[key];
    if (typeof value === 'string' && value.trim()) return value.trim();
    if (typeof value === 'number' && Number.isFinite(value)) return String(value);
  }
  return undefined;
};

const pickNumber = (object: any, keys: string[]) => {
  for (const key of keys) {
    const value = Number(object?.[key]);
    if (Number.isFinite(value) && value > 0) return value;
  }
  return undefined;
};

const mapItem = (raw: any): ShortDramaItem => {
  const item = raw?.book_data || raw?.video_data || raw?.series_data || raw || {};
  const id = pickValue(item, [
    'series_id',
    'seriesId',
    'video_id',
    'videoId',
    'book_id',
    'bookId',
    'id',
  ]);
  const title = pickValue(item, [
    'title',
    'series_name',
    'seriesName',
    'video_name',
    'book_name',
    'name',
  ]);
  const cover = pickValue(item, [
    'thumb_url',
    'cover_url',
    'coverUrl',
    'cover',
    'pic',
    'poster',
  ]);
  const episodeCount = pickNumber(item, [
    'episode_count',
    'episodeCount',
    'total_episode',
    'video_count',
    'episode_num',
  ]);
  const score = pickValue(item, ['score', 'heat', 'play_count', 'playCount', 'hot']);
  const tags = Array.isArray(item.tags)
    ? item.tags.map((tag: any) => (typeof tag === 'string' ? tag : tag?.name)).filter(Boolean)
    : [];
  return {
    id: String(id || ''),
    provider: 'fanqie',
    title: String(title || '未命名短剧'),
    cover: cover || undefined,
    description:
      pickValue(item, ['abstract', 'description', 'desc', 'intro', 'summary']) || undefined,
    episodeCount,
    subtitle:
      [episodeCount ? `全 ${episodeCount} 集` : undefined, score ? `热度 ${score}` : undefined]
        .filter(Boolean)
        .join(' · ') || undefined,
    score: score || undefined,
    author: pickValue(item, ['author', 'actor', 'author_name']) || undefined,
    category: pickValue(item, ['category', 'category_name', 'type_name']) || undefined,
    tags: tags.length ? tags : undefined,
  };
};

const extractList = (payload: any): { rows: any[]; nextOffset?: number } => {
  const data = unwrap(payload);
  if (Array.isArray(data)) return { rows: data };
  const tabs = Array.isArray(data?.search_tabs)
    ? data.search_tabs
    : Array.isArray(payload?.search_tabs)
      ? payload.search_tabs
      : [];
  if (tabs.length) {
    const tab = tabs.find((item: any) => Number(item?.tab_type) === 11) || tabs[0];
    const rows = Array.isArray(tab?.data) ? tab.data : [];
    const nextOffset = Number(tab?.next_offset);
    return { rows, nextOffset: Number.isFinite(nextOffset) ? nextOffset : undefined };
  }
  const candidates = [
    data?.items,
    data?.list,
    data?.videos,
    data?.book_list,
    data?.cell_data,
    payload?.items,
  ];
  const rows = candidates.find((value) => Array.isArray(value)) || [];
  const nextOffset = Number(data?.next_offset ?? data?.nextOffset);
  return { rows, nextOffset: Number.isFinite(nextOffset) ? nextOffset : undefined };
};

const mapPage = (payload: any): ShortDramaPage => {
  const { rows, nextOffset } = extractList(payload);
  const items = rows.map(mapItem).filter((item) => item.id);
  const nextCursor = nextOffset !== undefined ? String(nextOffset) : undefined;
  return {
    items,
    hasMore: Boolean(nextOffset !== undefined),
    cursor: nextCursor,
    nextOffset,
  };
};

export const feed = async (cursor?: string): Promise<ShortDramaPage> =>
  mapPage(await request(`/api/v1/search?query=${encodeURIComponent('短剧')}&tab_type=11&offset=${encodeURIComponent(cursor || '0')}`));

export const search = async (query: string, cursor?: string): Promise<ShortDramaPage> =>
  mapPage(
    await request(
      `/api/v1/search?query=${encodeURIComponent(query)}&tab_type=11&offset=${encodeURIComponent(cursor || '0')}`
    )
  );

export const detail = async (id: string): Promise<ShortDramaDetail> => {
  const [detailPayload, relatedPayload] = await Promise.all([
    request(`/api/v1/series/${encodeURIComponent(id)}`),
    request(`/api/v1/series/${encodeURIComponent(id)}/related`).catch(() => null),
  ]);
  const data = unwrap(detailPayload);
  const raw = data?.video_data || data?.series || data;
  const base = mapItem(raw);
  const rawEpisodes =
    raw?.episodes ||
    raw?.video_list ||
    raw?.episode_list ||
    raw?.chapters ||
    data?.episodes ||
    [];
  const episodes: ShortDramaEpisode[] = (Array.isArray(rawEpisodes) ? rawEpisodes : []).map(
    (episode: any, index: number) => ({
      id: String(
        pickValue(episode, ['vid', 'video_id', 'videoId', 'item_id', 'itemId', 'id']) || index + 1
      ),
      number: Number(episode?.episode_no || episode?.episode_index || episode?.order || index + 1),
      title:
        pickValue(episode, ['title', 'name', 'video_name']) || `第 ${index + 1} 集`,
      cover: pickValue(episode, ['thumb_url', 'cover_url', 'cover', 'pic']) || undefined,
      playable: episode?.disable_play !== true,
    })
  );
  const related = relatedPayload
    ? extractList(relatedPayload)
        .rows.map(mapItem)
        .filter((item) => item.id && item.id !== base.id)
        .slice(0, 12)
    : [];
  return { ...base, episodes, related };
};
