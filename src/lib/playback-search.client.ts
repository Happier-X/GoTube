import { getAuthInfoFromBrowserCookie } from './auth';
import { isEpisodeCacheFresh } from './episode-freshness';
import { isSpecialSourceContext } from './special-source.client';
import { isDeferredTVBoxSource } from './tvbox';
import type { SearchResult } from './types';

type Snapshot = {
  status: 'complete' | 'partial';
  results: SearchResult[];
  query: string;
  updatedAt: number;
};

type Progress = (results: SearchResult[]) => void;

// 只对已经过片名和类型筛选的结果提前起播。优选开启时给第二个候选短暂的到达窗口。
export async function firstPlayableSources(
  load: (progress: Progress) => Promise<SearchResult[]>,
  year: string, episodeIndex: number, optimize: boolean
): Promise<SearchResult[]> {
  let ready!: Progress;
  const early = new Promise<SearchResult[]>(resolve => { ready = resolve; });
  let timer: ReturnType<typeof setTimeout> | undefined;
  let done = false;
  try {
    const full = load(results => {
      if (done || !year) return;
      const usable = results.filter(item =>
        item.year === year && item.episodes?.[episodeIndex] && !isDeferredTVBoxSource(item.source)
      );
      if (!usable.length) return;
      if (!optimize || usable.length > 1) ready(usable);
      else if (!timer) timer = setTimeout(() => ready(usable), 250);
    });
    return await Promise.race([full, early]);
  } finally {
    done = true;
    clearTimeout(timer);
  }
}
type ActiveSearch = {
  request: Promise<SearchResult[]>;
  listeners: Set<Progress>;
  latest: SearchResult[];
};
const pending = new Map<string, ActiveSearch>();

function canStream() {
  if (typeof EventSource === 'undefined') return false;
  const config = (window as Window & { RUNTIME_CONFIG?: { FLUID_SEARCH?: boolean } }).RUNTIME_CONFIG;
  try {
    const saved = localStorage.getItem('fluidSearch');
    if (saved === 'true' || saved === 'false') return saved === 'true';
  } catch {
    // 无法读取本机设置时沿用站点默认值。
  }
  return config?.FLUID_SEARCH !== false;
}

type SearchResponse = Pick<Snapshot, 'results' | 'status'>;

function streamSources(params: URLSearchParams, publish: Progress) {
  return new Promise<SearchResponse | null>((resolve, reject) => {
    let stream: EventSource;
    try {
      stream = new EventSource(`/api/search/ws?${params}`);
    } catch {
      resolve(null);
      return;
    }
    const items = new Map<string, SearchResult>();
    let closed = false;
    let flush: number | undefined;
    const emit = () => {
      flush = undefined;
      publish(Array.from(items.values()));
    };
    const finish = (complete: boolean, timedOut = false) => {
      if (closed) return;
      closed = true;
      stream.close();
      window.clearTimeout(timeout);
      window.clearTimeout(flush);
      if (!complete && !items.size) {
        if (timedOut) reject(new Error('搜索播放源超时'));
        else resolve(null);
        return;
      }
      const results = Array.from(items.values()).sort((a, b) => (b.weight ?? 0) - (a.weight ?? 0));
      resolve({ results, status: complete ? 'complete' : 'partial' });
    };
    // 服务端各源限时 20 秒，留出连接和传输时间，禁止浏览器断线后无限重连。
    const timeout = window.setTimeout(() => finish(false, true), 25000);
    stream.onerror = () => finish(false);
    stream.onmessage = event => {
      if (closed || !event.data) return;
      let data;
      try {
        data = JSON.parse(event.data);
      } catch {
        finish(false);
        return;
      }
      if (data?.type === 'complete') return finish(true);
      if (data?.type !== 'source_result' || !Array.isArray(data.results)) return;
      const first = !items.size;
      for (const item of data.results) {
        if (!item?.source || !item.id || !item.title) continue;
        items.set(JSON.stringify([item.source, item.id]), item);
      }
      if (!items.size || !data.results.length) return;
      if (first) emit();
      else if (flush === undefined) flush = window.setTimeout(emit, 100);
    };
  });
}

async function loadSources(params: URLSearchParams, progress?: Progress): Promise<SearchResponse> {
  if (progress && canStream()) {
    const streamed = await streamSources(params, progress);
    // 已有结果时保留可用片源，不因半途断线再次请求全部片源。
    if (streamed) return streamed;
  }
  const response = await fetch(`/api/search?${params}`, { cache: 'no-store' });
  if (!response.ok) throw new Error('搜索播放源失败');
  const data = await response.json();
  return { results: Array.isArray(data.results) ? data.results : [], status: 'complete' };
}

function cacheKey(query: string, special: boolean) {
  const username = getAuthInfoFromBrowserCookie()?.username;
  if (!username || !query.trim()) return null;
  return 'search_cache_tvbox_' + JSON.stringify([username, special, query.trim()]);
}

export function readSearchCache(query: string, special = isSpecialSourceContext()): Snapshot | null {
  const key = cacheKey(query, special);
  if (!key) return null;
  try {
    const raw = sessionStorage.getItem(key);
    if (!raw) return null;
    const snapshot: Snapshot = JSON.parse(raw);
    return (snapshot.status === 'complete' || snapshot.status === 'partial') &&
      snapshot.query === query.trim() && Array.isArray(snapshot.results) ? snapshot : null;
  } catch {
    return null;
  }
}

export function writeSearchCache(
  query: string, results: SearchResult[], status: Snapshot['status'] = 'complete',
  special = isSpecialSourceContext()
) {
  const key = cacheKey(query, special);
  if (!key || !results.length) return;
  try {
    sessionStorage.setItem(key, JSON.stringify({
      query: query.trim(), results, status, updatedAt: Date.now(),
    }));
  } catch {
    // 隐私模式或存储空间不足时仍可正常播放。
  }
}

export function clearSearchCache(query: string, special = isSpecialSourceContext()) {
  const key = cacheKey(query, special);
  if (!key) return;
  pending.delete(key);
  try {
    sessionStorage.removeItem(key);
  } catch {
    // 浏览器可能禁用了会话存储。
  }
}

// 详情页的搜索可能在点击播放后才返回，播放页直接接着等待同一请求。
export async function getPlaybackSources(
  query: string,
  special = isSpecialSourceContext(),
  { snapshot = readSearchCache(query, special), onProgress }: {
    snapshot?: Snapshot | null;
    onProgress?: Progress;
  } = {}
): Promise<SearchResult[]> {
  const term = query.trim();
  if (!term) return [];
  if (snapshot?.status === 'complete' && snapshot.query === term &&
    snapshot.results.length && isEpisodeCacheFresh(snapshot.updatedAt)) return snapshot.results;
  const key = cacheKey(term, special);
  const existing = key && pending.get(key);
  if (existing) {
    if (onProgress) {
      existing.listeners.add(onProgress);
      if (existing.latest.length) onProgress(existing.latest);
    }
    return existing.request;
  }

  const params = new URLSearchParams({ q: term, fresh: '1' });
  if (special) params.set('special', '1');
  const listeners = new Set<Progress>();
  if (onProgress) listeners.add(onProgress);
  const current = () => key === cacheKey(term, special) && (!key || pending.get(key) === active);
  const publish = (items: SearchResult[]) => {
    if (!current()) return;
    active.latest = items;
    listeners.forEach(listener => listener(items));
  };
  const request = loadSources(params, onProgress ? publish : undefined)
    .then(({ results, status }) => {
      if (!current()) return [];
      if (key) writeSearchCache(term, results, status, special);
      return results;
    }).finally(() => {
      if (key && pending.get(key) === active) pending.delete(key);
      listeners.clear();
    });
  const active: ActiveSearch = { request, listeners, latest: [] };
  if (key) pending.set(key, active);
  return request;
}
