import type { SearchResult } from './types';

export function probeTimeoutMs() {
  try {
    const saved = Number(localStorage.getItem('speedTestTimeout'));
    if (Number.isFinite(saved) && saved >= 4000) return Math.min(saved, 30000);
  } catch {
    // 浏览器禁止访问本地存储时使用默认值。
  }
  return 4000;
}

export function episodeProbeUrl(source: SearchResult, episodeIndex: number) {
  const url = source.episodes?.[episodeIndex];
  if (!url) return null;
  const hls = /\.m3u/i.test(url) || !/\.(mp4|flv|webm|mkv|avi|mov)(\?.*)?$/i.test(url);
  if (source.proxyMode && hls) {
    return `/api/proxy/vod/m3u8?url=${encodeURIComponent(url)}&source=${encodeURIComponent(source.source)}`;
  }
  return url;
}

// 快速模式最多同时探测三个候选。首个成功后只等待已经在途的对照结果。
export function runSourceProbes<T>(
  sources: SearchResult[],
  strategy: 'fast' | 'full',
  timeoutMs: number,
  signal: AbortSignal,
  probe: (source: SearchResult, signal: AbortSignal) => Promise<T | null>
): Promise<T[]> {
  if (!sources.length || signal.aborted) return Promise.resolve([]);
  const fast = strategy === 'fast';
  const controller = new AbortController();
  return new Promise(resolve => {
    const results = new Map<number, T>();
    let cursor = 0;
    let running = 0;
    let grace: ReturnType<typeof setTimeout> | undefined;
    let deadline: ReturnType<typeof setTimeout> | undefined;
    const finish = () => {
      if (controller.signal.aborted) return;
      clearTimeout(grace);
      clearTimeout(deadline);
      signal.removeEventListener('abort', finish);
      controller.abort();
      // 分数相同时维持原有推荐顺序。
      resolve(Array.from(results.keys()).sort((a, b) => a - b).map(index => results.get(index)!));
    };
    const pump = () => {
      if (controller.signal.aborted) return;
      if (fast && results.size) {
        if (results.size >= 2 || running === 0) finish();
        else if (grace === undefined) grace = setTimeout(finish, 250);
        return;
      }
      while (running < (fast ? 3 : 4) && cursor < sources.length) {
        const index = cursor++;
        running++;
        probe(sources[index], controller.signal)
          .then(result => {
            if (result !== null && !controller.signal.aborted) results.set(index, result);
          })
          .catch(() => undefined)
          .finally(() => {
            running--;
            pump();
          });
      }
      if (!running) finish();
    };
    signal.addEventListener('abort', finish, { once: true });
    if (fast) deadline = setTimeout(finish, timeoutMs);
    pump();
  });
}
