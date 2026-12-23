import { createHmac, timingSafeEqual } from 'node:crypto';
import type { NextRequest } from 'next/server';

const playlistPath = '/api/proxy-m3u8';
const segmentPath = '/api/proxy-m3u8/segment';
const playbackLifetime = 24 * 60 * 60 * 1000;

export function appPlaybackAdBlock(request: NextRequest): boolean | undefined {
  const ua = request.headers.get('user-agent')?.toLowerCase();
  if (!ua?.includes('moontvplus app') && !ua?.includes('gotube app')) return;
  const value = request.nextUrl.searchParams.get('adblock');
  if (value === 'true' || value === 'false') return value === 'true';
}

function httpUrl(raw: string, base?: URL): URL | undefined {
  try {
    const url = new URL(raw, base);
    if (/^https?:$/.test(url.protocol) && !url.username && !url.password) {
      return url;
    }
  } catch {
    return;
  }
}

function mediaSignature(
  path: string,
  params: URLSearchParams,
  password: string
) {
  const values = ['url', 'source', 'adblock', 'proxySegments', 'expires'];
  return createHmac('sha256', password)
    .update(
      JSON.stringify([
        'moontvplus-app-hls',
        path,
        ...values.map((key) => params.get(key)),
      ])
    )
    .digest('hex');
}

export function verifyAppHlsTicket(
  path: string,
  params: URLSearchParams
): boolean {
  const password = process.env.PASSWORD;
  const signature = params.get('sig') || '';
  const expires = Number(params.get('expires'));
  if (
    !password ||
    !/^[a-f0-9]{64}$/.test(signature) ||
    !Number.isSafeInteger(expires) ||
    expires <= Date.now()
  ) {
    return false;
  }
  return timingSafeEqual(
    Buffer.from(signature, 'hex'),
    Buffer.from(mediaSignature(path, params, password), 'hex')
  );
}

function mediaPath(path: string, params: URLSearchParams, expires?: string) {
  if (expires) {
    const password = process.env.PASSWORD;
    if (!password) throw new Error('Media tickets require site authentication');
    params.set('expires', expires);
    params.set('sig', mediaSignature(path, params, password));
  }
  return `${path}?${params}`;
}

export function hlsPlaylistPath(
  url: string,
  source: string,
  adBlock: boolean,
  proxySegments = false,
  expires?: string
) {
  const params = new URLSearchParams({ url, source });
  const token = process.env.NEXT_PUBLIC_PROXY_M3U8_TOKEN;
  if (token?.trim()) params.set('token', token);
  if (!adBlock) params.set('adblock', 'false');
  if (proxySegments) params.set('proxySegments', 'true');
  return mediaPath(playlistPath, params, expires);
}

export function appHlsSegmentPath(
  url: string,
  source: string,
  expires: string
) {
  return mediaPath(segmentPath, new URLSearchParams({ url, source }), expires);
}

export function appHlsPlaybackURL(
  raw: string,
  site: URL,
  source: string,
  adBlock: boolean,
  proxyMode: boolean,
  declaredHls = false
): string {
  if (typeof raw !== 'string' || !raw.trim()) return '';
  let original = raw.trim();
  let url = httpUrl(original, site);
  if (!url) return '';

  const sameSite = url.origin === site.origin;
  const vodProxy = sameSite && url.pathname === '/api/proxy/vod/m3u8';
  const playlistProxy = sameSite && url.pathname === playlistPath;
  const proxySegments =
    proxyMode ||
    vodProxy ||
    (playlistProxy && url.searchParams.get('proxySegments') === 'true');
  if (vodProxy || playlistProxy) {
    original = url.searchParams.get('url') || '';
    url = httpUrl(original);
    if (!url) return '';
  } else if (sameSite && url.pathname.startsWith('/api/')) {
    // Script resolvers and live proxies keep their own authentication and dispatch.
    return '';
  } else if (!/^https?:\/\//i.test(original)) {
    original = url.href;
  }

  if (url.origin === site.origin && url.pathname.startsWith('/api/')) return '';
  if (/\.(?:mp4|m4v|mov|webm|mkv|flv|mpd|ts)$/i.test(url.pathname)) return '';
  const isHls =
    declaredHls || vodProxy || playlistProxy || /\.m3u8?$/i.test(url.pathname);
  if (!isHls || (!adBlock && !proxySegments && !playlistProxy)) return '';

  // Full proxying requires a site-issued ticket even when the public playlist token is unset.
  if (proxySegments && !process.env.PASSWORD) return '';
  const expires = proxySegments
    ? String(Date.now() + playbackLifetime)
    : undefined;
  return hlsPlaylistPath(original, source, adBlock, proxySegments, expires);
}
