type Connection = EventTarget & {
  type?: string;
  effectiveType?: string;
  saveData?: boolean;
};

export function getPreloadConnection() {
  return (navigator as Navigator & { connection?: Connection }).connection;
}

export function preloadLevel(connection = getPreloadConnection()) {
  if (!navigator.onLine || document.hidden || connection?.saveData ||
    ['cellular', 'none'].includes(connection?.type ?? '') ||
    ['slow-2g', '2g', '3g'].includes(connection?.effectiveType ?? '')) return 'off';
  // effectiveType=4g 只表示估算网速，不能据此判定 Wi-Fi。
  return connection?.type === 'wifi' || connection?.type === 'ethernet'
    ? 'segment' : 'manifest';
}

export function readyToPreload(
  video: Pick<HTMLVideoElement, 'currentTime' | 'duration' | 'playbackRate' |
    'paused' | 'seeking' | 'ended' | 'buffered' | 'readyState'>,
  outro: number
) {
  const { currentTime, duration, playbackRate, buffered } = video;
  const end = duration + Math.min(0, outro);
  const remaining = end - currentTime;
  if (video.paused || video.seeking || video.ended || video.readyState < 3 ||
    !Number.isFinite(end) || playbackRate <= 0 || remaining <= 0 ||
    currentTime < end * 0.9 || remaining > 45 * playbackRate) return false;
  const required = Math.min(end, currentTime + 8 * playbackRate);
  for (let i = 0; i < buffered.length; i++) {
    if (buffered.start(i) <= currentTime && buffered.end(i) >= required) return true;
  }
  return false;
}

// 仅预取可直连的外部媒体，避免把代理或动态解析接口当作普通资源请求。
function mediaUrl(input: string, base: string) {
  const url = new URL(input, base);
  if (!['http:', 'https:'].includes(url.protocol) || url.origin === location.origin ||
    url.username || url.password || url.pathname.startsWith('/api/')) return null;
  return url;
}

async function readLimited(response: Response, limit: number, asText: boolean) {
  const reader = response.body?.getReader();
  if (!reader) return null;
  if (!response.ok || Number(response.headers.get('content-length')) > limit) {
    await reader.cancel();
    return null;
  }
  const decoder = asText ? new TextDecoder() : null;
  let text = '';
  for (;;) {
    const { done, value } = await reader.read();
    if (done) return text + (decoder?.decode() ?? '');
    limit -= value.byteLength;
    if (limit < 0) {
      await reader.cancel();
      return null;
    }
    if (decoder) text += decoder.decode(value, { stream: true });
  }
}

export async function warmNextPlaylist(input: string, signal: AbortSignal) {
  const url = mediaUrl(input, location.href);
  if (!url || !/\.m3u8$/i.test(url.pathname) || preloadLevel() === 'off') return;
  const options: RequestInit & { priority: 'low' } = {
    signal, priority: 'low', credentials: 'omit', referrerPolicy: 'no-referrer',
  };
  const response = await fetch(url.href, options);
  const text = await readLimited(response, 256 * 1024, true);
  if (!text?.trimStart().startsWith('#EXTM3U') || signal.aborted ||
    preloadLevel() !== 'segment' || !text.includes('#EXT-X-ENDLIST') ||
    /#EXT-X-(STREAM-INF|KEY|BYTERANGE|MAP|GAP|I-FRAMES-ONLY)/.test(text)) return;

  // 只读普通点播列表的首片，不猜测码率、密钥、字节范围或初始化片段。
  const first = text.split(/\r?\n/).map(line => line.trim())
    .find(line => line && !line.startsWith('#'));
  if (!first) return;
  const segment = mediaUrl(first, response.url || url.href);
  if (!segment || !/\.ts$/i.test(segment.pathname)) return;
  await readLimited(await fetch(segment.href, options), 2 * 1024 * 1024, false);
}

export function startEpisodePreload(video: HTMLVideoElement, url: string) {
  const controller = new AbortController();
  const { signal } = controller;
  const cancel = () => controller.abort();
  const connection = getPreloadConnection();
  const events = ['pause', 'seeking', 'waiting', 'stalled', 'ended', 'emptied'];
  for (const event of events) video.addEventListener(event, cancel);
  window.addEventListener('offline', cancel);
  document.addEventListener('visibilitychange', cancel);
  connection?.addEventListener('change', cancel);
  const timeout = window.setTimeout(cancel, 8000);
  const done = warmNextPlaylist(url, signal).catch(() => undefined).finally(() => {
    window.clearTimeout(timeout);
    for (const event of events) video.removeEventListener(event, cancel);
    window.removeEventListener('offline', cancel);
    document.removeEventListener('visibilitychange', cancel);
    connection?.removeEventListener('change', cancel);
  });
  return { cancel, done, signal };
}
