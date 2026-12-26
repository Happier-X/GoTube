import { parseStringPromise } from 'xml2js';

import type { ApiSite } from '@/lib/config';
import { EpisodeCache } from '@/lib/episode-freshness';
import { parseJsonLosslessIntegers } from '@/lib/json';
import type { BoxRow } from '@/lib/tvbox';
import type { SearchResult } from '@/lib/types';
import { kindOf, runtimeEndpoint } from './box-config';
import { readBox, publicHttp } from './box-http';

type Video = Record<string, unknown>;
type Episode = { title: string; flag: string; value: string };
const cached = new EpisodeCache<Video[]>();
const str = (value: unknown) => String(value ?? '').trim();

async function videos(text: string): Promise<Video[]> {
  if (!text.trimStart().startsWith('<')) {
    const result = parseJsonLosslessIntegers<{ list: Video[] }>(text);
    if (!Array.isArray(result?.list)) throw new Error('接口未返回视频列表');
    return result.list;
  }
  if (/<!DOCTYPE/i.test(text)) throw new Error('不支持的 XML');
  const data = await parseStringPromise(text, { trim: true });
  const list = data?.rss?.list?.[0];
  if (list === undefined) throw new Error('无效的 XML 视频列表');
  return (list.video || []).map(
    (v: {
      id?: string[];
      name?: string[];
      pic?: string[];
      year?: string[];
      note?: string[];
      type?: string[];
      des?: string[];
      dl?: { dd?: { $?: { flag?: string }; _?: string }[] }[];
    }) => {
      const lines: { $?: { flag?: string }; _?: string }[] =
        v.dl?.[0]?.dd || [];
      return {
        vod_id: v.id?.[0],
        vod_name: v.name?.[0],
        vod_pic: v.pic?.[0],
        vod_year: v.year?.[0],
        vod_remarks: v.note?.[0],
        type_name: v.type?.[0],
        vod_content: v.des?.[0],
        vod_play_from: lines.map((l) => l.$?.flag || '').join('$$$'),
        vod_play_url: lines.map((l) => l._ ?? l).join('$$$'),
      };
    }
  );
}

async function query(
  site: ApiSite,
  params: Record<string, string>,
  timeout?: number
) {
  const kind = kindOf(site.key);
  const runtime = kind === 'js' || kind === 'drpy' || kind === 'jar';
  const api = runtime ? runtimeEndpoint(site.key) : site.api;
  if (!api || !kind) throw new Error('源未绑定运行服务');
  const url = new URL(api);
  for (const [k, v] of Object.entries(params)) url.searchParams.set(k, v);
  const { text } = await readBox(url.href, { runtime, timeout });
  return text;
}

export async function boxList(
  site: ApiSite,
  mode: 'search' | 'detail',
  value: string,
  refresh = false,
  timeout?: number
) {
  const kind = kindOf(site.key);
  const params: Record<string, string> =
    mode === 'search'
      ? kind === 'jar'
        ? { do: 'search', key: value, pg: '1', quick: 'false' }
        : { wd: value, pg: '1' }
      : kind === 'jar'
      ? { do: 'detail', ids: value }
      : { ac: 'detail', ids: value };
  if (kind === 'cms' || kind === 'xml') params.ac = 'videolist';
  const load = async () => videos(await query(site, params, timeout));
  if (timeout !== undefined) return load();
  return cached.get(
    JSON.stringify([site.key, site.api, mode, value]),
    load,
    refresh
  );
}

function episodes(v: Video, lazy: boolean) {
  const flags = str(v.vod_play_from).split('$$$');
  let best: Episode[] = [];
  str(v.vod_play_url)
    .split('$$$')
    .forEach((line, i) => {
      const parts: Episode[] = [];
      for (const pair of line.split('#')) {
        const pos = pair.indexOf('$');
        const value = pair.slice(pos + 1).trim();
        if (!value || (!lazy && !publicHttp(value))) continue;
        parts.push({
          title: pos > 0 ? pair.slice(0, pos) : String(parts.length + 1),
          flag: flags[i] || '',
          value,
        });
      }
      if (parts.length > best.length) best = parts;
    });
  return best;
}

function lazySite(site: ApiSite) {
  return !['cms', 'xml'].includes(kindOf(site.key) || '');
}

function videoId(raw: string) {
  return /^[\w-]+$/.test(raw) && !raw.startsWith('tb64_')
    ? raw
    : 'tb64_' + Buffer.from(raw).toString('base64url');
}

function rawId(id: string) {
  if (!/^[\w-]{1,8192}$/.test(id)) throw new Error('无效影片编号');
  return id.startsWith('tb64_')
    ? Buffer.from(id.slice(5), 'base64url').toString('utf8')
    : id;
}

export async function boxResults(
  site: ApiSite,
  mode: 'search' | 'detail',
  value: string,
  refresh = false
) {
  const list = await boxList(site, mode, value, refresh);
  const results: SearchResult[] = [];
  for (const v of list) {
    if (!v || !str(v.vod_id) || !str(v.vod_name)) continue;
    const id = videoId(str(v.vod_id));
    const lazy = lazySite(site);
    const parts = episodes(v, lazy);
    const urls = parts.map((ep, index) => {
      if (!lazy) return ep.value;
      // Pass only the index. Look up the original play identifier on the server.
      const query = new URLSearchParams({
        key: 'tvbox:' + site.key,
        sourceId: id,
        episodeIndex: String(index),
      });
      return '/api/source-script/play?' + query;
    });
    results.push({
      id,
      title: str(v.vod_name),
      poster: publicHttp(v.vod_pic),
      source: site.key,
      source_name: site.name,
      year: str(v.vod_year).match(/\d{4}/)?.[0] || '',
      desc: str(v.vod_content).replace(/<[^>]*>/g, ''),
      type_name: str(v.type_name),
      vod_remarks: str(v.vod_remarks),
      vod_total: Number(v.vod_total) || undefined,
      episodes: urls,
      episodes_titles: parts.map((p) => p.title),
      proxyMode: site.proxyMode,
    });
  }
  return results;
}

export async function boxDetail(site: ApiSite, id: string) {
  const matches = await boxResults(site, 'detail', rawId(id));
  const result =
    matches.find((r) => r.id === id) ??
    (matches.length === 1 ? matches[0] : undefined);
  if (!result?.episodes.length) throw new Error('该源无可用分集');
  return result;
}

export async function boxPlay(site: ApiSite, id: string, index: number) {
  if (!kindOf(site.key) || !lazySite(site)) throw new Error('无效播放源');
  const list = await boxList(site, 'detail', rawId(id));
  const v =
    list.find((v) => videoId(str(v.vod_id)) === id) ??
    (list.length === 1 ? list[0] : undefined);
  const ep = v && episodes(v, true)[index];
  if (!ep) throw new Error('该集不可用');
  const raw = await query(
    site,
    kindOf(site.key) === 'jar'
      ? { do: 'player', flag: ep.flag, id: ep.value }
      : { flag: ep.flag, play: ep.value }
  );
  const data = JSON.parse(raw);
  const url = publicHttp(data.url);
  if (!url || Number(data.parse) === 1 || Number(data.jx) === 1)
    throw new Error('运行服务未返回直连媒体地址');
  return {
    url,
    type: /\.m3u8(?:$|\?)/i.test(url) ? 'hls' : 'auto',
    headers: {},
  };
}

export async function checkBoxRow(row: BoxRow) {
  const start = Date.now();
  try {
    if (row.kind === 'live') {
      const { text } = await readBox(row.url, {
        ua: row.ua,
        timeout: 5000,
        limit: 5 * 1024 * 1024,
      });
      if (!/#EXTINF|,#genre#/i.test(text)) throw new Error();
    } else {
      const site = { key: row.key, api: row.url, name: row.name };
      const hits = await boxList(site, 'search', '电影', true, 5000);
      if (!hits.length) return [row.key, '接口可达，未搜到结果'];
    }
    return [row.key, '响应 ' + (Date.now() - start) + ' ms'];
  } catch {
    return [row.key, '检测失败'];
  }
}
