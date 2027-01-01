import { createHash } from 'crypto';
import JSON5 from 'json5';

import type { AdminConfig } from '@/lib/admin.types';
import {
  BoxKind,
  BoxParseRule,
  BoxPreview,
  BoxRow,
  localBox,
  pastedBox,
  phoneApi,
  PhoneSpider,
} from '@/lib/tvbox';

import { publicHttp, readBox } from './box-http';
import { runtimeEndpoint } from './box-runtime';
export { runtimeEndpoint } from './box-runtime';

type Dict = Record<string, unknown>;
function object(v: unknown): v is Dict {
  return !!v && typeof v === 'object' && !Array.isArray(v);
}
function list(v: unknown) {
  return Array.isArray(v) ? v.filter(object) : [];
}
function links(v: unknown): Dict[] {
  const values = Array.isArray(v) ? v : [v];
  return values
    .map((entry) => (typeof entry === 'string' ? { url: entry } : entry))
    .filter(object);
}
function str(v: unknown) {
  return typeof v === 'string' ? v.trim() : '';
}
function hash(text: string) {
  return createHash('sha256').update(text).digest('hex').slice(0, 20);
}
const safeParseHeader = (name: string) => {
  const lower = name.toLowerCase();
  return (
    /^[A-Za-z0-9-]{1,40}$/.test(name) &&
    !['authorization', 'cookie', 'proxy-authorization', 'host'].includes(lower)
  );
};
export function cleanBoxParses(input: unknown): BoxParseRule[] {
  if (!Array.isArray(input)) return [];
  const out: BoxParseRule[] = [];
  const seen = new Set<string>();
  for (const item of input.slice(0, 64)) {
    if (!object(item) || Number(item.type) !== 1) continue;
    // TVBox JSON parsers append the encoded page URL; strip a {url} placeholder
    // when present, otherwise keep the fixed prefix untouched.
    const rawUrl = str(item.url).trim();
    const endpoint = rawUrl.endsWith('{url}') ? rawUrl.slice(0, -6) : rawUrl;
    if (!endpoint || !endpoint.startsWith('https://')) continue;
    const parsed = new URL(endpoint);
    if (
      publicHttp(endpoint) !== endpoint ||
      parsed.protocol !== 'https:' ||
      parsed.username ||
      parsed.password ||
      parsed.port ||
      !/^[a-z0-9.-]+\.[a-z]{2,}$/i.test(parsed.hostname)
    )
      continue;
    if (seen.has(endpoint)) continue;
    seen.add(endpoint);
    const flags = Array.isArray(item.flags)
      ? item.flags
          .map(str)
          .filter((f) => f && f.length <= 64)
          .slice(0, 32)
      : [];
    const headers: Record<string, string> = {};
    if (object(item.headers))
      for (const [k, v] of Object.entries(item.headers))
        if (safeParseHeader(k) && str(v) && str(v).length <= 512)
          headers[k] = str(v);
    out.push({
      ...(str(item.name) ? { name: str(item.name).slice(0, 60) } : {}),
      type: 1,
      url: endpoint,
      ...(flags.length ? { flags } : {}),
      ...(Object.keys(headers).length ? { headers } : {}),
    });
  }
  return out;
}
export function kindOf(site: string | { key: string; tvboxKey?: string }) {
  const key = typeof site === 'string' ? site : site.tvboxKey || site.key;
  return /^tb_(cms|xml|t4|jar|js|drpy)_[a-f0-9]{20}$/.exec(key)?.[1] as
    | BoxKind
    | undefined;
}
function parseDoc(raw: string): unknown {
  let text = raw.trim().replace(/^\uFEFF/, '');
  if (!/^[{[/]/.test(text)) {
    const b64 = text.includes('**') ? text.slice(text.indexOf('**') + 2) : text;
    if (/^[\w+/=\s-]+$/.test(b64))
      text = Buffer.from(b64, 'base64').toString('utf8');
  }
  try {
    return JSON5.parse(text);
  } catch {
    throw new Error('无法解析订阅，请检查地址或加密格式');
  }
}
function endpoint(v: unknown, base: string) {
  const s = str(v);
  if (!s || /^(?:csp_|assets:|clan:|file:|proxy:)/i.test(s)) return '';
  return publicHttp(s, base);
}
export function parseBox(
  raw: string,
  base: string,
  identity = base
): BoxPreview {
  const folders: BoxPreview['folders'] = [];
  const folderUrls = new Set<string>();
  const rows: BoxRow[] = [];
  const seen = new Set<string>();
  function add(
    kind: BoxKind,
    name: string,
    url: string,
    extra: Partial<BoxRow> = {},
    id = url
  ) {
    const key = 'tb_' + kind + '_' + hash(id);
    if (seen.has(key) || (url && seen.has(canonical(url)))) return;
    if (url) seen.add(canonical(url));
    seen.add(key);
    rows.push({ kind, key, name: (name || kind).slice(0, 120), url, ...extra });
  }
  if (/^(?:#EXTM3U|.*,#genre#)/im.test(raw.trim())) {
    add('live', new URL(base).hostname, identity);
    return { folders, rows };
  }
  const json = parseDoc(raw);
  // A bare array can mix repository links and inline site definitions.
  // Never follow a site's auxiliary URL as another repository.
  const root: unknown = Array.isArray(json)
    ? {
        sites: json.filter((v) => object(v) && 'api' in v),
        urls: json.filter((v) => !object(v) || !('api' in v)),
      }
    : json;
  if (!object(root)) throw new Error('需要 TVBox 配置或直播列表');
  for (const folder of [
    ...links(root.storeHouse),
    ...links(root.urls),
    ...links(root.warehouses),
  ]) {
    const url = endpoint(folder.url ?? folder.sourceUrl, base);
    if (url && url !== identity && !folderUrls.has(url)) {
      if (folders.length >= 200) throw new Error('订阅过大，请分仓导入');
      folderUrls.add(url);
      folders.push({
        url,
        name: (
          str(folder.name) ||
          str(folder.sourceName) ||
          new URL(url).hostname
        ).slice(0, 100),
      });
    }
  }
  const sites =
    object(root.sites) && 'api' in root.sites ? [root.sites] : list(root.sites);
  for (const site of sites) {
    const api = str(site.api),
      ext = str(site.ext),
      id = str(site.key) || api;
    const name = str(site.name) || id;
    const type = Number(site.type ?? 1);
    const asset = api.split(';')[0];
    const kind: BoxKind =
      type === 4
        ? 't4'
        : /drpy|dr2\.min\.js|dr2\.js/i.test(api)
        ? 'drpy'
        : /\.m?js(?:$|\?)/i.test(asset)
        ? 'js'
        : /^(?:csp_|com\.github\.catvod\.spider\.)/i.test(api) || type === 3
        ? 'jar'
        : type === 0
        ? 'xml'
        : type === 1
        ? 'cms'
        : 'unknown';
    if (kind === 'js' || kind === 'drpy' || kind === 'jar') {
      const binding = identity + '\n' + id;
      const key = 'tb_' + kind + '_' + hash(binding);
      const script =
        kind === 'jar'
          ? str(site.jar) || str(root.spider)
          : kind === 'drpy'
          ? ext || asset
          : asset;
      const rule = endpoint(script.split(';')[0], base) || script;
      const jar = publicHttp(rule);
      const init =
        typeof site.ext === 'object' && site.ext !== null
          ? JSON.stringify(site.ext)
          : ext;
      const spider = api
        .replace(/^csp_/, '')
        .replace(/^com\.github\.catvod\.spider\./, '');
      // DRPY runs the referenced rule with our bundled helpers, never the feed's interpreter.
      const engine = kind === 'jar' ? undefined : kind;
      const phone =
        (!engine || ((engine === 'js' || !!ext) && /\.m?js$/i.test(jar))) &&
        !runtimeEndpoint(key) &&
        (engine || /^[a-zA-Z_][a-zA-Z0-9_]{0,95}$/.test(spider)) &&
        id.length <= 256 &&
        jar.startsWith('https://') &&
        !new URL(jar).port &&
        !jar.includes('?') &&
        /^[a-z0-9.-]{1,245}\.[a-z]{2,}$/.test(new URL(jar).hostname) &&
        init.length <= 4096
          ? {
              jar,
              ...(engine ? { engine } : {}),
              spider: engine || spider,
              siteKey: id,
              ext: engine === 'drpy' ? '' : init,
            }
          : undefined;
      add(
        kind,
        name,
        'https://tvbox.invalid/' + key,
        {
          rule: [id, api, rule].filter(Boolean).join(' · ').slice(0, 700),
          phone,
          reason: runtimeEndpoint(key) ? undefined : '需绑定独立运行服务',
        },
        binding
      );
      continue;
    }
    let url = endpoint(api, base);
    if (url && kind === 't4' && site.ext) {
      const u = new URL(url);
      u.searchParams.set('extend', ext || JSON.stringify(site.ext));
      url = u.href;
    }
    if (kind === 'unknown' || !url || url.length > 4096)
      add('unknown', name, '', { reason: '不支持的接口或地址' }, id);
    else
      add(
        kind,
        name,
        url,
        {},
        str(site.key) ? identity + '\n' + str(site.key) : url
      );
  }
  for (const live of links(root.lives)) {
    const url = endpoint(live.url, base);
    const ua = str(live.ua);
    if (url)
      add(
        'live',
        str(live.name) || new URL(url).hostname,
        url,
        {
          ua: /^[\x20-\x7e]{1,256}$/.test(ua) ? ua : undefined,
          epg: endpoint(live.epg, base) || undefined,
        },
        str(live.name) ? identity + '\n' + str(live.name) : url
      );
    else
      add(
        'unknown',
        str(live.name),
        '',
        { reason: '需要独立的直播列表地址' },
        str(live.name)
      );
  }
  if (!rows.length && !folders.length)
    throw new Error('订阅中没有可识别的仓库或源');
  if (rows.length > 1000) throw new Error('订阅过大，请分仓导入');
  const parses = cleanBoxParses(root.parses);
  return { folders, rows, ...(parses.length ? { parses } : {}) };
}

export async function loadBox(url: string, ua?: string) {
  const result = await readBox(url, { ua });
  return parseBox(result.text, result.url, url);
}

function canonical(url: string) {
  // Never trim a slash from a query value (it can be part of a token).
  const query = url.indexOf('?');
  return query < 0
    ? url.replace(/\/+$/, '')
    : url.slice(0, query).replace(/\/+$/, '') + url.slice(query);
}

// Only a manual, version-checked owner import can authorize executable
// content. Never take a digest, network policy or class override from a feed.
export function approvePhoneRows(
  preview: BoxPreview,
  keys: string[],
  pins: unknown
) {
  const approved: Record<string, PhoneSpider> = {};
  for (const row of preview.rows) {
    if (!row.phone || !keys.includes(row.key)) continue;
    const pin = object(pins) && pins[row.phone.jar];
    const devicePin = object(pin) && pin.devicePin === true;
    if (
      !object(pin) ||
      typeof pin.sha256 !== 'string' ||
      (devicePin ? pin.sha256 !== '' : !/^[a-f0-9]{64}$/.test(pin.sha256)) ||
      !Array.isArray(pin.hosts) ||
      pin.hosts.length > 12 ||
      !pin.hosts.every(
        (h) =>
          typeof h === 'string' &&
          /^[a-z0-9.-]{1,245}\.[a-z]{2,}$/i.test(h) &&
          publicHttp('https://' + h + '/') === 'https://' + h + '/'
      )
    ) {
      throw new Error('请先核对手机插件的 SHA-256 和允许访问的域名');
    }
    approved[row.key] = {
      ...row.phone,
      sha256: pin.sha256,
      hosts: pin.hosts,
      ...(devicePin ? { devicePin: true as const } : {}),
    };
  }
  return approved;
}
type SavedSource =
  | AdminConfig['SourceConfig'][number]
  | NonNullable<AdminConfig['LiveConfig']>[number];

function savedUrl(source: SavedSource) {
  return publicHttp('api' in source ? source.api : source.url);
}

// Derive the local list from stored data, never from browser-supplied URLs.
export function localPreview(cfg: AdminConfig): BoxPreview {
  const managed = new Set(
    cfg.TVBoxSubscriptions?.flatMap((s) => (s.url === localBox ? [] : s.keys))
  );
  const rows: BoxRow[] = [];
  for (const source of [...cfg.SourceConfig, ...(cfg.LiveConfig || [])]) {
    if (managed.has(source.key)) continue;
    const url = savedUrl(source);
    const kind = 'api' in source ? 'cms' : 'live';
    const key = 'tb_' + kind + '_' + hash(localBox + '\n' + source.key);
    const row: BoxRow = { key, name: source.name, kind, url };
    if (!url || url.startsWith(phoneApi) || source.key.startsWith('tb_'))
      row.reason = '需要可用的原始公网地址，请从原订阅重新导入';
    else if ('url' in source) {
      row.ua = source.ua;
      row.epg = source.epg;
      if (source.epg && !publicHttp(source.epg))
        row.reason = '节目单地址不适合迁移';
    }
    rows.push(row);
  }
  if (!rows.length) throw new Error('暂无可迁移的旧源');
  return { rows, folders: [] };
}

// Keep the original GoTube key for history, permission lists and bookmarks.
// The subscription row key remains separate so refresh follows the original
// row even when its URL changes. Never guess between two local identities.
export function markDuplicates(
  preview: BoxPreview,
  cfg: AdminConfig,
  url?: string
) {
  const owners = new Map<string, string>();
  for (const sub of cfg.TVBoxSubscriptions || []) {
    for (const key of sub.keys) owners.set(key, sub.url);
  }
  const byUrl = new Map<string, SavedSource[]>();
  const byRow = new Map<string, SavedSource>();
  const keys = new Set<string>(),
    collisions = new Set<string>();
  for (const source of [...cfg.SourceConfig, ...(cfg.LiveConfig || [])]) {
    if (keys.has(source.key)) collisions.add(source.key);
    keys.add(source.key);
    byRow.set(source.tvboxKey || source.key, source);
    const address = canonical(savedUrl(source));
    if (!address) continue;
    const group = byUrl.get(address) || [];
    group.push(source);
    byUrl.set(address, group);
  }
  for (const row of preview.rows) {
    delete row.reuse;
    if (row.reason || !row.url) continue;
    const matches = byUrl.get(canonical(row.url)) || [];
    const bound = byRow.get(row.key);
    if (
      matches.length > 1 ||
      (bound && matches.length && bound !== matches[0])
    ) {
      row.reason = '地址与多个源冲突，请先检查旧源';
      continue;
    }
    const source = bound || matches[0];
    if (!source) continue;
    const owner = owners.get(source.key);
    if (owner && owner !== url) {
      row.reason = '已由其他订阅管理';
      continue;
    }
    if (source.key === row.key) {
      if (url === localBox || collisions.has(source.key))
        row.reason = '标识冲突，无法合并';
      continue;
    }
    const live = 'url' in source;
    if (
      (owner && !bound) ||
      source.key.startsWith('tb_') ||
      collisions.has(source.key) ||
      !source.key ||
      !['cms', 'xml', 'live'].includes(row.kind) ||
      (row.kind === 'live') !== live
    ) {
      row.reason = '已存在同地址的源，类型或标识冲突';
    } else {
      row.reuse = {
        key: source.key,
        name: source.name,
        disabled: !!source.disabled,
      };
    }
  }
  return preview;
}

// Subscription updates never remove local entries or reset manual switches.
export function mergeBox(
  cfg: AdminConfig,
  url: string,
  preview: BoxPreview,
  keys: string[],
  auto: boolean,
  refresh = false,
  approved: Record<string, PhoneSpider> = {},
  options: { name?: string; ua?: string; playlist?: string } = {}
) {
  const selected = new Set(keys);
  const old = cfg.TVBoxSubscriptions?.find((s) => s.url === url);
  const android = { ...old?.android };
  const sources = [...cfg.SourceConfig],
    lives = [...(cfg.LiveConfig || [])];
  // Moving an approved source to a new host requires explicit review.
  const originChanged = (previous?: string, next?: string) =>
    !!next && (!previous || new URL(previous).origin !== new URL(next).origin);
  const accepted: string[] = [];
  for (const row of markDuplicates(preview, cfg, url).rows) {
    const key = row.reuse?.key ?? row.key;
    if (!selected.has(refresh ? key : row.key)) continue;
    if (url === localBox) {
      if (!row.reuse || row.reason || refresh) continue;
      const list = row.kind === 'live' ? lives : sources;
      const index = list.findIndex((s) => s.key === key);
      if (index < 0) continue;
      list[index] = { ...list[index], tvboxKey: row.key };
      accepted.push(key);
      continue;
    }
    // A scheduled refresh may update an existing link, never claim a new one.
    if (refresh && row.reuse && !old?.keys.includes(key)) continue;
    const name = row.reuse?.name ?? row.name;
    const pin = refresh ? android[row.key] : approved[row.key];
    if (pin) {
      if (pin.devicePin && android[key]?.sha256)
        throw new Error('已有站长校验版本的插件不能改为手机首次信任');
      if (
        !row.phone ||
        pin.engine !== row.phone.engine ||
        pin.jar !== row.phone.jar ||
        pin.spider !== row.phone.spider ||
        pin.siteKey !== row.phone.siteKey ||
        pin.ext !== row.phone.ext
      )
        continue;
      android[key] = pin;
    } else if (row.reason || (refresh && row.phone)) continue;
    else delete android[row.key];
    if (row.kind === 'live') {
      const i = lives.findIndex((s) => s.key === key);
      if (
        refresh &&
        (i < 0 ||
          originChanged(lives[i].url, row.url) ||
          originChanged(lives[i].epg, row.epg))
      )
        continue;
      const entry = {
        ...lives[i],
        key,
        name,
        url: row.url,
        ua:
          options.ua ||
          old?.ua ||
          row.ua ||
          (row.reuse ? lives[i]?.ua : undefined),
        epg: row.epg ?? (row.reuse ? lives[i]?.epg : undefined),
        ...(row.reuse ? { tvboxKey: row.key } : {}),
        from: lives[i]?.from ?? ('custom' as const),
      };
      if (i < 0) lives.push(entry);
      else lives[i] = entry;
    } else {
      const i = sources.findIndex((s) => s.key === key);
      const api = pin ? phoneApi + key : row.url;
      if (refresh && (i < 0 || originChanged(sources[i].api, api))) continue;
      const entry = {
        ...sources[i],
        key,
        name,
        api,
        ...(row.reuse ? { tvboxKey: row.key } : {}),
        from: sources[i]?.from ?? ('custom' as const),
      };
      if (i < 0) sources.push(entry);
      else sources[i] = entry;
    }
    accepted.push(key);
  }
  if (!accepted.length) throw new Error('未找到可同步的已选源，已保留原配置');
  const freshParses = cleanBoxParses(preview.parses);
  const next = {
    ...(old?.name && { name: old.name }),
    ...(old?.ua && { ua: old.ua }),
    ...options,
    url,
    android: Object.keys(android).length ? android : undefined,
    ...(url !== localBox
      ? { parses: freshParses.length ? freshParses : old?.parses }
      : {}),
    keys: refresh
      ? keys
      : Array.from(new Set([...(old?.keys || []), ...accepted])),
    auto: url !== localBox && !pastedBox(url) && auto,
    checked: new Date().toISOString(),
    problem:
      refresh && accepted.length < keys.length
        ? '部分源不可用，已保留旧配置'
        : undefined,
  };
  return {
    ...cfg,
    SourceConfig: sources,
    LiveConfig: lives,
    TVBoxSubscriptions: [
      ...(cfg.TVBoxSubscriptions || []).filter((s) => s.url !== url),
      next,
    ],
  };
}
