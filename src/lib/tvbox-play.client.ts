import { appendSpecialSourceParam } from './special-source.client';
import { tvboxPlayPath } from './tvbox';

export async function resolveBoxMedia(
  raw: string,
  source: string,
  signal?: AbortSignal
) {
  const path = tvboxPlayPath(raw);
  if (!path) return raw;
  const query = new URLSearchParams(path.slice(path.indexOf('?') + 1));
  if (!source || query.get('key') !== 'tvbox:' + source)
    throw new Error('TVBox 分集与片源不匹配');
  const response = await fetch(appendSpecialSourceParam(path), {
    signal,
    cache: 'no-store',
  });
  if (!response.ok) throw new Error('TVBox 分集解析失败');
  const { url } = await response.json();
  if (typeof url !== 'string' || !/^https?:\/\//i.test(url))
    throw new Error('TVBox 未返回播放地址');
  return url;
}

export function boxMediaUrls(
  url: string,
  source: string,
  proxyMode: boolean,
  adFilter = true
) {
  if (
    !/^https?:\/\//i.test(url) ||
    (/\.(mp4|flv|webm|mkv|avi|mov)(\?.*)?$/i.test(url) && !/\.m3u/i.test(url))
  )
    return { src: url };
  const query = new URLSearchParams({ url, source });
  if (proxyMode) return { src: '/api/proxy/vod/m3u8?' + query };
  const token = (process.env.NEXT_PUBLIC_PROXY_M3U8_TOKEN || '').trim();
  if (token) query.set('token', token);
  if (!adFilter) query.set('adblock', 'false');
  return { src: url, proxy: '/api/proxy-m3u8?' + query };
}
