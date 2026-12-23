/* eslint-disable @typescript-eslint/no-explicit-any */

import crypto from 'node:crypto';

import type {
  ShortDramaDetail,
  ShortDramaEpisode,
  ShortDramaItem,
  ShortDramaPage,
  ShortDramaPlayback,
} from './types';

const BASE_URL = (process.env.DONGPAN_BASE_URL || 'https://www.dongpian.ai').replace(/\/$/, '');
const USER_AGENT =
  'Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36';

const HEADER_SITE_HOST = 'X-AI-Movie-Site-Host';
const HEADER_TIMESTAMP = 'x-ai-movie-timestamp';
const HEADER_NONCE = 'x-ai-movie-nonce';
const HEADER_SIGNATURE = 'x-ai-movie-signature';
const HEADER_CLIENT_NAME = 'x-ai-movie-client-name';
const HEADER_CLIENT_VERSION = 'x-ai-movie-client-version';
const HEADER_PROTOCOL_VERSION = 'x-ai-movie-protocol-version';

const SITE_HOST = 'www.dongpian.ai';
const CLIENT_NAME = 'movie-search-frontend';
const CLIENT_VERSION = '1.0.0';
const PROTOCOL_VERSION = '2026-07-05.library-v2.playback-v1';
const SESSION_COOKIE_NAME = 'ai_movie_session';

const trim = (value: unknown) => (typeof value === 'string' ? value.trim() : '');
const firstNonEmpty = (...values: unknown[]) => {
  for (const value of values) {
    const text = trim(value);
    if (text) return text;
  }
  return '';
};
const parseNumber = (value: unknown) => {
  const number = Number(value);
  return Number.isFinite(number) ? number : 0;
};
const parseInteger = (value: unknown) => {
  const number = Math.trunc(parseNumber(value));
  return number > 0 ? number : 0;
};
const parseStringList = (value: unknown) =>
  Array.isArray(value)
    ? value
        .map((entry) =>
          typeof entry === 'string' ? entry.trim() : trim(entry?.name || entry?.title)
        )
        .filter(Boolean)
    : [];

const hmacHex = (secret: string, message: string) =>
  crypto.createHmac('sha256', secret).update(message).digest('hex');
const randomHex = (bytes: number) => crypto.randomBytes(bytes).toString('hex');

let cachedSecret = trim(process.env.DONGPAN_HMAC_SECRET);
let secretPromise: Promise<string> | null = null;
let sessionCookie = '';
let sessionPromise: Promise<string> | null = null;

const isAllRepeatHex = (value: string) => {
  if (!value) return true;
  return value.split('').every((character) => character === value[0]);
};

const extractSecretFromBundle = (source: string) => {
  const index = source.indexOf(HEADER_SIGNATURE);
  if (index >= 0) {
    const slice = source.slice(Math.max(0, index - 512), Math.min(source.length, index + 1024));
    const near = /["']([0-9a-f]{64,68})["']/.exec(slice);
    if (near?.[1] && !isAllRepeatHex(near[1])) return near[1];
  }
  const pattern = /["']([0-9a-f]{64,68})["']/g;
  let match: RegExpExecArray | null;
  while ((match = pattern.exec(source)) !== null) {
    if (match[1] && !isAllRepeatHex(match[1])) return match[1];
  }
  return '';
};

const fetchSecretFromSite = async (): Promise<string> => {
  const rootResponse = await fetch(`${BASE_URL}/`, {
    headers: { 'User-Agent': USER_AGENT },
    cache: 'no-store',
    signal: AbortSignal.timeout(20000),
  });
  if (!rootResponse.ok) {
    throw new Error(`懂片帝站点初始化失败（HTTP ${rootResponse.status}）`);
  }
  const html = await rootResponse.text();
  const candidates: string[] = [];
  const seen = new Set<string>();
  const collect = (pattern: RegExp) => {
    let match: RegExpExecArray | null;
    while ((match = pattern.exec(html)) !== null) {
      const reference = trim(match[1]);
      if (!reference) continue;
      try {
        const resolved = new URL(reference, `${BASE_URL}/`).toString();
        if (!seen.has(resolved)) {
          seen.add(resolved);
          candidates.push(resolved);
        }
      } catch {
        // ignore invalid references
      }
    }
  };
  collect(/(?:src|href)=["']([^"']*movie-card-runtime-[^"']*\.js[^"']*)["']/gi);
  collect(/(?:src|href)=["']([^"']*assets\/[^"']+\.js[^"']*)["']/gi);
  for (const bundleUrl of candidates.slice(0, 6)) {
    try {
      const bundleResponse = await fetch(bundleUrl, {
        headers: { 'User-Agent': USER_AGENT },
        cache: 'no-store',
        signal: AbortSignal.timeout(20000),
      });
      if (!bundleResponse.ok) continue;
      const secret = extractSecretFromBundle(await bundleResponse.text());
      if (secret) return secret;
    } catch {
      // try next bundle
    }
  }
  throw new Error('懂片帝签名初始化失败');
};

const getSecret = async (forceRefresh = false): Promise<string> => {
  if (cachedSecret && !forceRefresh) return cachedSecret;
  if (!secretPromise) {
    cachedSecret = '';
    secretPromise = fetchSecretFromSite()
      .then((secret) => {
        cachedSecret = secret;
        return secret;
      })
      .finally(() => {
        secretPromise = null;
      });
  }
  return secretPromise;
};

interface SignedResult {
  status: number;
  headers: Headers;
  text: string;
  json: any;
}

const isInvalidSignature = (status: number, body: string) => {
  if (status !== 401) return false;
  if (body.includes('invalid_request_signature')) return true;
  try {
    return JSON.parse(body)?.error?.code === 'invalid_request_signature';
  } catch {
    return false;
  }
};

const signedFetch = async (
  method: string,
  pathAndQuery: string,
  options: { body?: string; withSession?: boolean; allowSessionRefresh?: boolean } = {}
): Promise<SignedResult> => {
  const url = `${BASE_URL}${pathAndQuery}`;
  const parsed = new URL(url);

  const send = async (secret: string, cookie: string) => {
    const timestamp = String(Date.now());
    const nonce = randomHex(16);
    const canonical = `${method.toUpperCase()}\n${parsed.pathname}${parsed.search}\n${timestamp}\n${nonce}`;
    const headers: Record<string, string> = {
      'User-Agent': USER_AGENT,
      Accept: 'application/json',
      [HEADER_SITE_HOST]: SITE_HOST,
      [HEADER_TIMESTAMP]: timestamp,
      [HEADER_NONCE]: nonce,
      [HEADER_SIGNATURE]: hmacHex(secret, canonical),
      [HEADER_CLIENT_NAME]: CLIENT_NAME,
      [HEADER_CLIENT_VERSION]: CLIENT_VERSION,
      [HEADER_PROTOCOL_VERSION]: PROTOCOL_VERSION,
    };
    if (options.body !== undefined) headers['Content-Type'] = 'application/json';
    if (cookie) headers.Cookie = `${SESSION_COOKIE_NAME}=${cookie}`;
    const response = await fetch(url, {
      method,
      headers,
      body: options.body,
      cache: 'no-store',
      signal: AbortSignal.timeout(20000),
    });
    const text = await response.text();
    let json: any = null;
    try {
      json = text ? JSON.parse(text) : null;
    } catch {
      json = null;
    }
    return { status: response.status, headers: response.headers, text, json };
  };

  const withSession = options.withSession !== false;
  let secret = await getSecret();
  let cookie = withSession ? await getSession() : '';
  let result = await send(secret, cookie);

  if (isInvalidSignature(result.status, result.text)) {
    secret = await getSecret(true);
    result = await send(secret, cookie);
  }

  if (
    result.status === 401 &&
    withSession &&
    options.allowSessionRefresh !== false
  ) {
    cookie = await getSession(true);
    result = await send(await getSecret(), cookie);
  }

  return result;
};

const getSession = async (forceRefresh = false): Promise<string> => {
  if (sessionCookie && !forceRefresh) return sessionCookie;
  if (!sessionPromise) {
    if (forceRefresh) sessionCookie = '';
    sessionPromise = (async () => {
      const result = await signedFetch('POST', '/v1/users/anonymous', {
        body: JSON.stringify({ anonymous_id: `web_${randomHex(16)}` }),
        withSession: false,
      });
      if (result.status < 200 || result.status >= 300) {
        throw new Error(`懂片帝匿名会话初始化失败（HTTP ${result.status}）`);
      }
      const setCookie = result.headers.get('set-cookie') || '';
      const match = setCookie.match(new RegExp(`${SESSION_COOKIE_NAME}=([^;]+)`));
      if (!match?.[1]) throw new Error('懂片帝匿名会话缺少 Cookie');
      sessionCookie = match[1];
      return match[1];
    })().finally(() => {
      sessionPromise = null;
    });
  }
  return sessionPromise;
};

const extractError = (result: SignedResult) => {
  const body = result.json;
  return (
    firstNonEmpty(
      body?.message,
      body?.error?.message,
      body?.error?.code,
      body?.code,
      typeof body?.error === 'string' ? body.error : '',
      result.text.slice(0, 160)
    ) || `HTTP ${result.status}`
  );
};

const requestJson = async <T = any>(
  method: string,
  pathAndQuery: string,
  body?: string
): Promise<T> => {
  const result = await signedFetch(method, pathAndQuery, { body });
  if (result.status < 200 || result.status >= 300) {
    throw new Error(`懂片帝接口错误：${extractError(result)}`);
  }
  return result.json as T;
};

const mapCard = (raw: any): ShortDramaItem => {
  const card = raw || {};
  const id = firstNonEmpty(
    card.variant_id,
    card.selected_variant_id,
    card.default_variant_id,
    card.id
  );
  const genres = parseStringList(card.genres);
  const area = trim(card.area);
  const year = parseInteger(card.year);
  const remarks = firstNonEmpty(card.remarks, card.episode_progress_text);
  const episodeCount =
    parseInteger(card.episode_count) ||
    parseInteger(card.total_episode_count) ||
    parseInteger(card.current_episode_count) ||
    parseInteger(card.available_episode_count);
  const score = firstNonEmpty(card.score, card.douban_score, card.rating);
  const heat = parseNumber(card.heat_value) || parseNumber(card.heat_score);
  const heatText = heat > 0 ? `热度 ${heat >= 10000 ? `${(heat / 10000).toFixed(1)}万` : heat}` : '';
  const subtitle = [remarks || (episodeCount ? `全 ${episodeCount} 集` : ''), score ? `评分 ${score}` : '', heatText]
    .filter(Boolean)
    .join(' · ');

  return {
    id,
    provider: 'dongpian',
    title: firstNonEmpty(card.title, '未命名短剧'),
    cover: firstNonEmpty(card.poster_url, card.cover_url) || undefined,
    description: firstNonEmpty(card.description, card.summary) || undefined,
    episodeCount: episodeCount || undefined,
    subtitle: subtitle || undefined,
    score: score || undefined,
    category: area || undefined,
    tags: [...genres, area, year ? String(year) : ''].filter(Boolean).slice(0, 8),
  };
};

export const feed = async (
  options: { sort?: string; cursor?: string } = {}
): Promise<ShortDramaPage> => {
  const params = new URLSearchParams();
  params.set('sort', options.sort === 'latest' ? 'latest' : 'hot');
  params.set('limit', '18');
  if (options.cursor) params.set('cursor', options.cursor);
  const raw = await requestJson('GET', `/v1/short-drama/feed?${params.toString()}`);
  const items = (Array.isArray(raw?.items) ? raw.items : [])
    .map((entry: any) => mapCard(entry?.card || entry))
    .filter((item: ShortDramaItem) => item.id);
  const nextCursor = trim(raw?.next_cursor) || undefined;
  const hasMore =
    typeof raw?.has_more === 'boolean' ? raw.has_more : Boolean(nextCursor);
  return { items, hasMore, cursor: nextCursor };
};

export const search = async (query: string, cursor?: string): Promise<ShortDramaPage> => {
  const page = Math.max(1, parseInt(cursor || '1', 10) || 1);
  const params = new URLSearchParams();
  params.set('page', String(page));
  params.set('limit', '24');
  params.set('q', query);
  params.set('query_mode', 'fast_v3');
  params.set('search_fields', 'all');
  params.set('kind', 'short_drama');
  const raw = await requestJson('GET', `/v1/browse/catalog?${params.toString()}`);
  const items = (Array.isArray(raw?.cards) ? raw.cards : [])
    .map(mapCard)
    .filter((item: ShortDramaItem) => item.id);
  const hasMore = Boolean(raw?.pagination?.has_more ?? raw?.has_more);
  return {
    items,
    hasMore,
    cursor: hasMore ? String(page + 1) : undefined,
  };
};

export const browse = async (options: {
  page?: number;
  limit?: number;
  area?: string;
  year?: string;
  sort?: string;
}): Promise<ShortDramaPage> => {
  const page = Math.max(1, options.page || 1);
  const limit = Math.min(48, Math.max(1, options.limit || 24));
  const params = new URLSearchParams();
  params.set('page', String(page));
  params.set('limit', String(limit));
  params.set('kind', 'short_drama');
  if (options.area) params.set('area', options.area);
  if (options.year) params.set('year', options.year);
  if (options.sort) {
    params.set('sort', options.sort);
    if (options.sort === 'trending') params.set('window', 'week');
  }
  const raw = await requestJson('GET', `/v1/browse/catalog?${params.toString()}`);
  const items = (Array.isArray(raw?.cards) ? raw.cards : [])
    .map(mapCard)
    .filter((item: ShortDramaItem) => item.id);
  const hasMore = Boolean(raw?.pagination?.has_more ?? raw?.has_more);
  return {
    items,
    hasMore,
    cursor: hasMore ? String(page + 1) : undefined,
  };
};

const fetchAllEpisodes = async (variantId: string): Promise<ShortDramaEpisode[]> => {
  const episodes: ShortDramaEpisode[] = [];
  const seen = new Set<string>();
  let offset = 0;
  const limit = 48;

  for (let guard = 0; guard < 60; guard += 1) {
    const params = new URLSearchParams();
    params.set('limit', String(limit));
    params.set('offset', String(offset));
    params.set('fallback', 'default');
    const raw = await requestJson(
      'GET',
      `/v1/catalog/${encodeURIComponent(variantId)}/episodes?${params.toString()}`
    );
    const rows = Array.isArray(raw?.episodes) ? raw.episodes : [];
    for (const row of rows) {
      const number = parseInteger(row?.number) || episodes.length + 1;
      const token = trim(row?.token) || undefined;
      const key = firstNonEmpty(row?.id, token, String(number));
      if (seen.has(key)) continue;
      seen.add(key);
      episodes.push({
        id: key,
        number,
        title: firstNonEmpty(row?.title) || `第 ${number} 集`,
        cover: firstNonEmpty(row?.cover_url, row?.poster_url) || undefined,
        playable: true,
        token,
      });
    }
    const pagination = raw?.episode_pagination || {};
    const totalCount = parseInteger(pagination.total_count);
    const hasMore =
      typeof pagination.has_more === 'boolean'
        ? pagination.has_more
        : Boolean(totalCount && offset + rows.length < totalCount);
    if (!hasMore || rows.length === 0) break;
    const nextOffset = parseInteger(pagination.offset) + parseInteger(pagination.limit);
    offset = nextOffset > offset ? nextOffset : offset + rows.length;
  }
  return episodes;
};

export const detail = async (id: string): Promise<ShortDramaDetail> => {
  const env = await requestJson(
    'GET',
    `/v1/catalog/${encodeURIComponent(id)}/detail`
  );
  const rawCard = env?.card && (env.card.id || env.card.variant_id || env.card.title) ? env.card : env;
  const card = mapCard({ ...env, ...rawCard });
  if (!card.id) card.id = id;
  const description = firstNonEmpty(env?.description, rawCard?.description, card.description);
  const totalCount =
    parseInteger(env?.total_episode_count) ||
    parseInteger(env?.episode_count) ||
    parseInteger(env?.current_episode_count) ||
    card.episodeCount;
  const progressText = firstNonEmpty(env?.episode_progress_text, env?.remarks);
  const episodes = await fetchAllEpisodes(id).catch(() => []);

  return {
    ...card,
    description: description || undefined,
    episodeCount: totalCount || episodes.length || undefined,
    subtitle:
      [progressText, card.score ? `评分 ${card.score}` : '', card.subtitle]
        .filter(Boolean)
        .filter((value, index, list) => list.indexOf(value) === index)
        .slice(0, 2)
        .join(' · ') || undefined,
    episodes,
    related: [],
  };
};

export const playback = async (
  episodeToken: string,
  variantId?: string
): Promise<ShortDramaPlayback> => {
  const token = trim(episodeToken);
  if (!token) throw new Error('缺少分集播放标识');

  const resolved = await requestJson(
    'GET',
    `/v1/playback/resolve/${encodeURIComponent(token)}?view=compact`
  );
  const lines: any[] = Array.isArray(resolved?.line_options)
    ? resolved.line_options
    : Array.isArray(resolved?.lines)
      ? resolved.lines
      : [];
  if (lines.length === 0) throw new Error('懂片帝暂无可用的播放线路');

  const sorted = [...lines].sort((a, b) => {
    const weightDiff = parseNumber(b?.preference_weight) - parseNumber(a?.preference_weight);
    if (weightDiff !== 0) return weightDiff;
    return parseNumber(b?.default_priority) - parseNumber(a?.default_priority);
  });

  let lastError = '';
  for (const line of sorted) {
    try {
      let activeLine = line;
      let streamUrl = trim(line?.url);
      let kind = trim(line?.url_kind);
      if (streamUrl.startsWith('resolve://') || line?.resolve_required) {
        const ticket = streamUrl.replace(/^resolve:\/\//, '');
        const response = await requestJson(
          'POST',
          '/v1/playback/resolve-line?view=compact',
          JSON.stringify({ ticket })
        );
        activeLine = response?.line || response || {};
        streamUrl = trim(activeLine?.url);
        kind = trim(activeLine?.url_kind) || kind;
      }
      if (!/^https?:\/\//i.test(streamUrl)) {
        lastError = '播放线路地址无效';
        continue;
      }
      const finalKind =
        kind === 'm3u8' || /\.m3u8(\?|$)/i.test(streamUrl) ? 'm3u8' : 'mp4';
      const headers =
        activeLine?.headers && typeof activeLine.headers === 'object'
          ? activeLine.headers
          : undefined;
      return {
        url: streamUrl,
        kind: finalKind,
        providerId:
          firstNonEmpty(activeLine?.provider_id, line?.provider_id, 'dongpian') || 'dongpian',
        label: firstNonEmpty(activeLine?.label, line?.label) || undefined,
        headers,
        variantId: trim(variantId) || undefined,
      };
    } catch (error) {
      lastError = error instanceof Error ? error.message : '播放地址解析失败';
    }
  }

  throw new Error(lastError || '懂片帝播放地址解析失败');
};
