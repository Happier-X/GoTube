import { getAuthInfoFromBrowserCookie } from './auth';
import { isSpecialSourceContext } from './special-source.client';
import type { SearchResult } from './types';

type Source = Pick<SearchResult, 'source' | 'proxyMode'>;
type Sample = { key: string; time: number; streak: number };
type Network = EventTarget & { type?: string; effectiveType?: string };
const lifetime = 30 * 60_000;
const cooldown = 5 * 60_000;
const neutral = () => 0;

function connection() {
  return (navigator as Navigator & { connection?: Network }).connection;
}

function scope() {
  try {
    if (typeof window === 'undefined' || isSpecialSourceContext() ||
      localStorage.getItem('enableOptimization') === 'false' ||
      localStorage.getItem('preferStrategy') === 'full' ||
      localStorage.getItem('preferMode') === 'resolution') return null;
    const user = getAuthInfoFromBrowserCookie()?.username;
    if (!user) return null;
    const network = connection();
    return {
      storage: 'gotube_source_performance_v1:' + user,
      network: network?.type || network?.effectiveType || 'unknown',
    };
  } catch {
    return null;
  }
}

// 只使用采集源标识，不保存影片、剧集、域名或带签名的播放地址。
function sourceKey(item: Source, network: string) {
  if (item.source === 'directplay' || !/^[\w.\u4e00-\u9fff-]{1,96}$/.test(item.source)) return '';
  return JSON.stringify([network, Boolean(item.proxyMode), item.source]);
}

function read(storage: string, now: number): Sample[] {
  try {
    const data = JSON.parse(localStorage.getItem(storage) || '[]');
    if (!Array.isArray(data)) return [];
    return data.filter(entry => entry && typeof entry.key === 'string' &&
      Number.isFinite(entry.time) && entry.time <= now && now - entry.time < lifetime &&
      [-1, 1, 2].includes(entry.streak)).slice(0, 48);
  } catch {
    return [];
  }
}

// 一次排序只读一次存储。连续两次达标才跳过快速测速，失败只暂时降级。
export function sourcePreference(): (item: Source) => number {
  const context = scope();
  if (!context) return neutral;
  const now = Date.now();
  const scores = new Map(read(context.storage, now).map(entry => [
    entry.key, entry.streak === 2 ? 1 : entry.streak < 0 && now - entry.time < cooldown ? -1 : 0,
  ]));
  return item => scores.get(sourceKey(item, context.network)) ?? 0;
}

export function observeSourcePlayback(video: HTMLVideoElement, item: Source) {
  const context = scope();
  if (!context || document.hidden || navigator.onLine === false) return;
  const key = sourceKey(item, context.network);
  if (!key) return;
  const network = connection();
  const started = performance.now();
  let startup: number | undefined;
  let playingAt: number | undefined;
  let position = 0;
  let recorded = false;
  let stopped = false;
  let stallTimer: number | undefined;

  const save = (outcome: 'fast' | 'slow' | 'failed') => {
    const current = scope();
    if (stopped || document.hidden || navigator.onLine === false ||
      current?.storage !== context.storage || current.network !== context.network) return;
    const now = Date.now();
    const entries = read(context.storage, now);
    const previous = entries.find(entry => entry.key === key);
    const next = entries.filter(entry => entry.key !== key);
    if (outcome !== 'slow') {
      const streak = outcome === 'failed' ? -1 : previous?.streak === 1 || previous?.streak === 2 ? 2 : 1;
      next.unshift({ key, time: now, streak });
    }
    try {
      localStorage.setItem(context.storage, JSON.stringify(next.slice(0, 48)));
    } catch {
      // 存储不可用不影响播放。
    }
  };

  function reset() {
    window.clearTimeout(stallTimer);
    stallTimer = undefined;
    playingAt = undefined;
  }
  function play() {
    if (video.paused || video.seeking || video.ended) return;
    reset();
    playingAt = performance.now();
    position = video.currentTime;
    startup ??= playingAt - started;
  }
  function progress() {
    if (recorded || playingAt === undefined || video.paused || video.seeking ||
      performance.now() - playingAt < 8000 || video.currentTime - position < 2) return;
    recorded = true;
    save(startup !== undefined && startup <= 2000 ? 'fast' : 'slow');
    video.removeEventListener('timeupdate', progress);
  }
  function waiting() {
    if (playingAt === undefined || video.paused || video.seeking || video.ended) return;
    reset();
    stallTimer = window.setTimeout(() => {
      if (!video.paused && !video.seeking && !video.ended && video.readyState < 3) fail();
    }, 2500);
  }
  function fail() {
    if (stopped) return;
    save('failed');
    stop();
  }
  function stop() {
    stopped = true;
    reset();
    video.removeEventListener('playing', play);
    video.removeEventListener('timeupdate', progress);
    video.removeEventListener('waiting', waiting);
    video.removeEventListener('pause', reset);
    video.removeEventListener('seeking', reset);
    video.removeEventListener('error', fail);
    document.removeEventListener('visibilitychange', stop);
    window.removeEventListener('offline', stop);
    network?.removeEventListener('change', stop);
  }
  video.addEventListener('playing', play);
  video.addEventListener('timeupdate', progress);
  video.addEventListener('waiting', waiting);
  video.addEventListener('pause', reset);
  video.addEventListener('seeking', reset);
  video.addEventListener('error', fail);
  document.addEventListener('visibilitychange', stop);
  window.addEventListener('offline', stop);
  network?.addEventListener('change', stop);
  return { fail, stop };
}
