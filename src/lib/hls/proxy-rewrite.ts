/**
 * 将 m3u8 中的相对链接转换为绝对链接，并把子播放列表/分片改为站点代理地址。
 * 覆盖 EXT-X-STREAM-INF、EXT-X-KEY、EXT-X-MAP、EXT-X-MEDIA 和分片行。
 */
export function resolveM3u8Links(
  m3u8Content: string,
  baseUrl: string,
  source: string,
  proxyOrigin: string,
  token: string,
  adBlockEnabled: boolean,
  proxySegments: boolean,
  paths?: {
    playlist: (url: string) => string;
    segment: (url: string) => string;
  }
): string {
  const lines = m3u8Content.split('\n');
  const resolvedLines: string[] = [];
  const absolute = (uri: string): string => new URL(uri, baseUrl).href;
  const needsSegmentProxy = source === 'directplay' || proxySegments;

  const playlistProxy = (url: string): string => {
    if (!/^https?:/i.test(url)) return url;
    if (paths) return proxyOrigin + paths.playlist(url);
    const tokenParam = token ? '&token=' + encodeURIComponent(token) : '';
    const adBlockParam = adBlockEnabled ? '' : '&adblock=false';
    const proxySegmentsParam = proxySegments ? '&proxySegments=true' : '';
    return (
      proxyOrigin +
      '/api/proxy-m3u8?url=' +
      encodeURIComponent(url) +
      (source ? '&source=' + encodeURIComponent(source) : '') +
      tokenParam +
      adBlockParam +
      proxySegmentsParam
    );
  };

  // Consecutive byte ranges often reference the same file. Reuse only the
  // last rewritten URL in this playlist, never across requests or tickets.
  let lastSegment = '';
  let lastPath = '';
  const segmentProxy = (url: string): string => {
    if (!/^https?:/i.test(url)) return url;
    if (paths) {
      if (url !== lastSegment) {
        lastPath = proxyOrigin + paths.segment(url);
        lastSegment = url;
      }
      return lastPath;
    }
    return (
      proxyOrigin +
      '/api/proxy/vod/segment?url=' +
      encodeURIComponent(url) +
      '&source=' +
      encodeURIComponent(source)
    );
  };

  let isNextLineUrl = false;

  for (const rawLine of lines) {
    let line = rawLine;

    if (line.startsWith('#EXT-X-KEY:') || line.startsWith('#EXT-X-MAP:')) {
      const uriMatch = line.match(/URI="([^"]+)"/);
      if (uriMatch?.[1]) {
        const uri = absolute(uriMatch[1]);
        const next = needsSegmentProxy ? segmentProxy(uri) : uri;
        line = line.replace(/URI="[^"]+"/, 'URI="' + next + '"');
      }
      resolvedLines.push(line);
      continue;
    }

    if (
      line.startsWith('#EXT-X-MEDIA:') ||
      line.startsWith('#EXT-X-I-FRAME-STREAM-INF:')
    ) {
      const uriMatch = line.match(/URI="([^"]+)"/);
      if (uriMatch?.[1]) {
        const uri = absolute(uriMatch[1]);
        line = line.replace(/URI="[^"]+"/, 'URI="' + playlistProxy(uri) + '"');
      }
      resolvedLines.push(line);
      continue;
    }

    if (line.startsWith('#')) {
      resolvedLines.push(line);
      if (line.startsWith('#EXT-X-STREAM-INF:')) isNextLineUrl = true;
      continue;
    }

    if (line.trim() === '') {
      resolvedLines.push(line);
      continue;
    }

    let url = absolute(line.trim());
    if (/\.m3u8?(?:[?#]|$)/i.test(url) || isNextLineUrl) {
      url = playlistProxy(url);
    } else if (needsSegmentProxy) {
      url = segmentProxy(url);
    }
    resolvedLines.push(url);
    isNextLineUrl = false;
  }

  return resolvedLines.join('\n');
}
