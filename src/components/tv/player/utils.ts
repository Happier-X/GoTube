import { getFreshEpisodeDetail } from '@/lib/episode-detail.client';
import { getPlaybackSources } from '@/lib/playback-search.client';
import type { SearchResult } from '@/lib/types';

export async function fetchTVDetail(params: {
  source?: string | null;
  id?: string | null;
  title?: string | null;
  fileName?: string | null;
}): Promise<{ detail: SearchResult; sources: SearchResult[] }> {
  const { source, id, title, fileName } = params;
  if (source && id) {
    const detail = await getFreshEpisodeDetail(source, id, false, fileName || '');
    return { detail, sources: [detail] };
  }

  if (!title) throw new Error('缺少片名');
  const sources = await getPlaybackSources(title, false);
  if (sources.length === 0) throw new Error('未找到播放源');
  let detail = sources[0];
  try {
    detail = await getFreshEpisodeDetail(detail.source, detail.id);
  } catch {
    // 详情源不可用时仍保留搜索返回的可播放结果。
  }
  return { detail, sources: [detail, ...sources.slice(1)] };
}

// 指定播放源时先显示当前剧集。仅页面需要候选列表，测速和切源不重复搜全站。
export async function fetchTVAlternates(detail: SearchResult, title?: string | null) {
  const results = await getPlaybackSources(title || detail.title, false);
  return [detail, ...results.filter(item =>
    item.source !== detail.source || item.id !== detail.id
  )];
}

export async function resolveTVEpisodeUrl(rawUrl: string, source?: string, proxyMode?: boolean, signal?: AbortSignal) {
  let url = rawUrl;
  const lazyPrefixes = ['/api/source-script/play'];
  if (lazyPrefixes.some((prefix) => url.startsWith(prefix))) {
    const separator = url.includes('?') ? '&' : '?';
    const res = await fetch(`${url}${separator}format=json`, { cache: 'no-store', signal });
    const data = await res.json();
    if (data.url) url = data.url;
  }

  const isM3u8 = url.toLowerCase().includes('.m3u') || !url.toLowerCase().match(/\.(mp4|flv|webm|mkv|avi|mov)(\?.*)?$/);
  if (proxyMode && source && isM3u8 && !url.startsWith('/api/proxy/')) {
    return `/api/proxy/vod/m3u8?url=${encodeURIComponent(url)}&source=${encodeURIComponent(source)}`;
  }
  return url;
}

export function formatTVTime(seconds: number) {
  if (!Number.isFinite(seconds) || seconds <= 0) return '00:00';
  const h = Math.floor(seconds / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  const s = Math.floor(seconds % 60);
  return h > 0
    ? `${h.toString().padStart(2, '0')}:${m.toString().padStart(2, '0')}:${s.toString().padStart(2, '0')}`
    : `${m.toString().padStart(2, '0')}:${s.toString().padStart(2, '0')}`;
}
