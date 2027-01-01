import { createHash } from 'crypto';

import { parseBox } from './box-config';
import { publicHttp } from './box-http';

// A non-HTTP base rejects relative endpoints: pasted documents have no origin.
export function pastedSubscription(input: unknown, name?: string) {
  if (typeof input !== 'string' || !input.trim())
    throw new Error('请粘贴订阅链接或配置');
  const text = input.trim();
  if (Buffer.byteLength(text) > 1024 * 1024)
    throw new Error('粘贴的配置不能超过 1 MB');
  const url = 'local:paste:' + createHash('sha256').update(text).digest('hex');
  if (/^[{[/]/.test(text)) return { url, preview: parseBox(text, url) };
  if (/^#EXTM3U|^#EXTINF:|^.*,#genre#/im.test(text)) {
    const lines = text
      .split(/\r?\n/)
      .map((line) => line.trim())
      .filter(Boolean);
    const m3u = lines.some(
      (line) => line.startsWith('#EXTM3U') || line.startsWith('#EXTINF:')
    );
    if (
      !lines.some((line, i) =>
        m3u
          ? line.startsWith('#EXTINF:') &&
            /(?:,\s*[^,\s]|tvg-name="[^"]+")/.test(line) &&
            publicHttp(lines[i + 1])
          : /^[^,]+,/.test(line) &&
            publicHttp(line.slice(line.indexOf(',') + 1))
      )
    )
      throw new Error('直播列表中没有可用的公网地址');
    const preview = parseBox('#EXTM3U', url);
    preview.rows[0].name = name || '粘贴的直播列表';
    return { url, preview, playlist: text };
  }
  const sites = [];
  for (const line of text.split(/\r?\n/)) {
    const match = /^([^|｜,，]*?)[|｜,，]\s*(https?:\/\/\S+)$/i.exec(
      line.trim()
    );
    if (!match || match[1].startsWith('#')) continue;
    const api = publicHttp(match[2]);
    if (!api) continue;
    const target = new URL(api);
    sites.push({
      api,
      name: match[1].trim() || target.hostname,
      type: /\/t4(?:\/|$)/i.test(target.pathname)
        ? 4
        : /\/at\/xml\b|[?&]at=xml\b/i.test(api)
        ? 0
        : 1,
    });
  }
  if (!sites.length)
    throw new Error(
      '请粘贴 HTTP 或 HTTPS 订阅链接、TVBox 配置或“名称|接口地址”列表'
    );
  return { url, preview: parseBox(JSON.stringify({ sites }), url) };
}
