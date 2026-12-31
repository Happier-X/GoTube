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
type BoxPage = { list: Video[]; total: number; pageCount: number };
const cached = new EpisodeCache<BoxPage>();
const str = (value: unknown) => String(value ?? '').trim();

function count(value: unknown) {
  const n = Number(value);
  return Number.isSafeInteger(n) && n > 0 ? n : 0;
}

async function xmlRoot(text: string) {
  if (/<!DOCTYPE/i.test(text)) throw new Error('不支持的 XML');
  return (await parseStringPromise(text, { trim: true }))?.rss;
}

type Envelope = {
  list?: unknown;
  total?: unknown;
  pagecount?: unknown;
  class?: unknown;
};

function readEnvelope(text: string): Envelope {
  const root = parseJsonLosslessIntegers<Envelope & { data?: unknown }>(
    text.trimStart()
  );
  if (Array.isArray(root)) return { list: root };
  if (!root || typeof root !== 'object') return {};
  const data = root.data;
  if (!data || typeof data !== 'object') return root;
  const inner: Envelope = Array.isArray(data) ? { list: data } : data;
  return {
    list: 'list' in root ? root.list : inner.list,
    class: 'class' in root ? root.class : inner.class,
    total: root.total ?? inner.total,
    pagecount: root.pagecount ?? inner.pagecount,
  };
}

async function videos(text: string): Promise<BoxPage> {
  if (!text.trimStart().startsWith('<')) {
    const result = readEnvelope(text);
    if (!Array.isArray(result.list)) throw new Error('接口未返回视频列表');
    const list = result.list.filter(
      (v): v is Video => !!v && typeof v === 'object' && !Array.isArray(v)
    );
    if (result.list.length && !list.length) throw new Error('无效的视频列表');
    return {
      list,
      total: count(result.total),
      pageCount: count(result.pagecount),
    };
  }
  const list = (await xmlRoot(text))?.list?.[0];
  if (list === undefined) throw new Error('无效的 XML 视频列表');
  const rows = (list.video || []).map(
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
  return {
    list: rows,
    total: count(list.$?.recordcount),
    pageCount: count(list.$?.pagecount),
  };
}

export async function boxQuery(
  site: ApiSite,
  params: Record<string, string>,
  timeout?: number
) {
  const kind = kindOf(site);
  const runtime = kind === 'js' || kind === 'drpy' || kind === 'jar';
  const api = runtime ? runtimeEndpoint(site.key) : site.api;
  if (!api || !kind) throw new Error('源未绑定运行服务');
  const url = new URL(api);
  const extend = url.searchParams.get('extend');
  if (kind === 't4' && extend && new TextEncoder().encode(extend).length > 1000) {
    // Match MyDouyin's form transport without forwarding rule data on redirects.
    url.searchParams.delete('extend');
    const form = new URLSearchParams({ ...params, extend });
    return (await readBox(url.href, { form, timeout, noRedirect: true })).text;
  }
  for (const [k, v] of Object.entries(params)) url.searchParams.set(k, v);
  const { text } = await readBox(url.href, { runtime, timeout });
  return text;
}

const categoryCache = new EpisodeCache<
  { id: string; name: string; pid: string }[]
>();

function siteIdentity(site: ApiSite) {
  return [
    site.key,
    site.tvboxKey,
    site.api,
    lazySite(site) ? runtimeEndpoint(site.key) : '',
  ];
}

export function boxCategories(site: ApiSite, timeout = 10000) {
  return categoryCache.get(JSON.stringify(siteIdentity(site)), () =>
    loadCategories(site, timeout)
  );
}

async function loadCategories(site: ApiSite, timeout: number) {
  const kind = kindOf(site);
  const text = await boxQuery(
    site,
    kind === 'jar'
      ? { do: 'home' }
      : kind === 't4'
      ? { filter: 'true' }
      : kind === 'cms' || kind === 'xml'
      ? { ac: 'list' }
      : {},
    timeout
  );
  if (text.trimStart().startsWith('<')) {
    const classes = (await xmlRoot(text))?.class?.[0]?.ty || [];
    return classes
      .map((c: { $?: { id?: string; pid?: string }; _?: string }) => ({
        id: str(c.$?.id),
        name: str(c._),
        pid: str(c.$?.pid) || '0',
      }))
      .filter((c: { id: string; name: string }) => c.id && c.name) as {
      id: string;
      name: string;
      pid: string;
    }[];
  }
  const classes = readEnvelope(text).class;
  return (Array.isArray(classes) ? classes : [])
    .filter((c): c is Video => !!c && typeof c === 'object')
    .map((c) => ({
      id: str(c.type_id),
      name: str(c.type_name),
      pid: str(c.type_pid) || '0',
    }))
    .filter((c) => c.id && c.name);
}

export async function boxPage(
  site: ApiSite,
  mode: 'search' | 'detail' | 'category',
  value: string,
  page = 1,
  refresh = false,
  timeout?: number
) {
  const kind = kindOf(site);
  if (!kind || !Number.isSafeInteger(page) || page < 1)
    throw new Error('无效的 TVBox 片源或页码');
  const pg = String(page);
  const params: Record<string, string> =
    mode === 'category'
      ? kind === 'jar'
        ? { do: 'category', tid: value, pg }
        : { ac: 'detail', t: value, pg }
      : mode === 'search'
      ? kind === 'jar'
        ? { do: 'search', key: value, pg, quick: 'false' }
        : kind === 't4'
        ? { wd: value, quick: 'false', ...(page > 1 ? { pg } : {}) }
        : { wd: value, pg }
      : kind === 'jar'
      ? { do: 'detail', ids: value }
      : { ac: 'detail', ids: value };
  if (kind === 'cms' || kind === 'xml') params.ac = 'videolist';
  const load = async () => videos(await boxQuery(site, params, timeout));
  if (timeout !== undefined) return load();
  return cached.get(
    JSON.stringify([siteIdentity(site), mode, value, page]),
    load,
    refresh
  );
}

export async function boxList(
  site: ApiSite,
  mode: 'search' | 'detail',
  value: string,
  refresh = false,
  timeout?: number
) {
  return (await boxPage(site, mode, value, 1, refresh, timeout)).list;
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
  return !['cms', 'xml'].includes(kindOf(site) || '');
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
  return boxVideos(site, await boxList(site, mode, value, refresh));
}

export function boxVideos(site: ApiSite, list: Video[]) {
  const results: SearchResult[] = [];
  for (const v of list) {
    if (!v || !str(v.vod_id) || !str(v.vod_name)) continue;
    // Existing CMS catalogues and mobile history already use the raw ID.
    const id = site.tvboxKey ? str(v.vod_id) : videoId(str(v.vod_id));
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
      // Keep the wire format recognized by Android 1.9.64. Only TVBox keys are accepted.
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
  const matches = await boxResults(
    site,
    'detail',
    site.tvboxKey ? id : rawId(id)
  );
  const result =
    matches.find((r) => r.id === id) ??
    (matches.length === 1 ? matches[0] : undefined);
  if (!result?.episodes.length) throw new Error('该源无可用分集');
  return result;
}

export async function boxPlay(site: ApiSite, id: string, index: number) {
  if (!kindOf(site) || !lazySite(site)) throw new Error('无效播放源');
  const list = await boxList(site, 'detail', rawId(id));
  const v =
    list.find((v) => videoId(str(v.vod_id)) === id) ??
    (list.length === 1 ? list[0] : undefined);
  const ep = v && episodes(v, true)[index];
  if (!ep) throw new Error('该集不可用');
  const raw = await boxQuery(
    site,
    kindOf(site) === 'jar'
      ? { do: 'player', flag: ep.flag, id: ep.value }
      : { flag: ep.flag, play: ep.value }
  );
  const data = JSON.parse(raw);
  const player = data?.url ? data : data?.data;
  const url = publicHttp(player?.url);
  if (!url || [data, player].some(
    (layer) => Number(layer?.parse) === 1 || Number(layer?.jx) === 1
  ))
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
