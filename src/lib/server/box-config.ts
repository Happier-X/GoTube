import { createHash } from 'crypto';
import JSON5 from 'json5';

import type { AdminConfig } from '@/lib/admin.types';
import {
  BoxKind,
  BoxPreview,
  BoxRow,
  phoneApi,
  PhoneSpider,
} from '@/lib/tvbox';
import { publicHttp, readBox } from './box-http';

type Dict = Record<string, unknown>;
function object(v: unknown): v is Dict {
  return !!v && typeof v === 'object' && !Array.isArray(v);
}
function list(v: unknown) {
  return Array.isArray(v) ? v.filter(object) : [];
}
function str(v: unknown) {
  return typeof v === 'string' ? v.trim() : '';
}
function hash(text: string) {
  return createHash('sha256').update(text).digest('hex').slice(0, 20);
}
export function runtimeEndpoint(key: string) {
  try {
    const map = JSON.parse(process.env.TVBOX_RUNTIMES || '{}');
    if (!Object.prototype.hasOwnProperty.call(map, key)) return '';
    const u = new URL(map[key]);
    return /^https?:$/.test(u.protocol) && !u.username && !u.password
      ? u.href
      : '';
  } catch {
    return '';
  }
}
export function kindOf(key: string) {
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
  const root = Array.isArray(json) ? { urls: json } : json;
  if (!object(root)) throw new Error('需要 TVBox 配置或直播列表');
  for (const folder of [
    ...list(root.storeHouse),
    ...list(root.urls),
    ...list(root.warehouses),
  ]) {
    const url = endpoint(folder.url ?? folder.sourceUrl, base);
    if (url && url !== identity && !folders.some((f) => f.url === url))
      folders.push({
        url,
        name: (
          str(folder.name) ||
          str(folder.sourceName) ||
          new URL(url).hostname
        ).slice(0, 100),
      });
  }
  for (const site of list(root.sites)) {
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
      const phone =
        kind === 'jar' &&
        !runtimeEndpoint(key) &&
        /^[a-zA-Z_][a-zA-Z0-9_]{0,95}$/.test(spider) &&
        id.length <= 256 &&
        jar.startsWith('https://') &&
        !new URL(jar).port &&
        !new URL(jar).search &&
        init.length <= 4096
          ? { jar, spider, siteKey: id, ext: init }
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
  for (const live of list(root.lives)) {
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
  if (rows.length > 1000 || folders.length > 200)
    throw new Error('订阅过大，请分仓导入');
  return { folders, rows };
}

export async function loadBox(url: string) {
  const result = await readBox(url);
  return parseBox(result.text, result.url, url);
}

function canonical(url: string) {
  return url.replace(/\/+$/, '');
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
    if (
      !object(pin) ||
      typeof pin.sha256 !== 'string' ||
      !/^[a-f0-9]{64}$/.test(pin.sha256) ||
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
    approved[row.key] = { ...row.phone, sha256: pin.sha256, hosts: pin.hosts };
  }
  return approved;
}
export function markDuplicates(preview: BoxPreview, cfg: AdminConfig) {
  const existing = new Map([
    ...cfg.SourceConfig.map((s) => [canonical(s.api), s.key] as const),
    ...(cfg.LiveConfig || []).map((s) => [canonical(s.url), s.key] as const),
  ]);
  for (const row of preview.rows) {
    const match = existing.get(canonical(row.url));
    if (match && match !== row.key) row.reason = '已存在同地址的源';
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
  approved: Record<string, PhoneSpider> = {}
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
  for (const row of markDuplicates(preview, cfg).rows) {
    if (!selected.has(row.key)) continue;
    const { key, name } = row;
    const pin = refresh ? android[key] : approved[key];
    if (pin) {
      if (
        !row.phone ||
        pin.jar !== row.phone.jar ||
        pin.spider !== row.phone.spider ||
        pin.siteKey !== row.phone.siteKey ||
        pin.ext !== row.phone.ext
      )
        continue;
      android[key] = pin;
    } else if (row.reason || (refresh && row.phone)) continue;
    else delete android[key];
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
        ua: row.ua,
        epg: row.epg,
        from: 'custom' as const,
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
        from: 'custom' as const,
      };
      if (i < 0) sources.push(entry);
      else sources[i] = entry;
    }
    accepted.push(key);
  }
  if (!accepted.length) throw new Error('未找到可同步的已选源，已保留原配置');
  const next = {
    url,
    android: Object.keys(android).length ? android : undefined,
    keys: refresh
      ? keys
      : Array.from(new Set([...(old?.keys || []), ...accepted])),
    auto,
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
