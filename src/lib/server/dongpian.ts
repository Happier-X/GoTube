import {
  createCipheriv,
  createDecipheriv,
  createHmac,
  hkdfSync,
  randomBytes,
} from 'crypto';

import { db } from '@/lib/db';

const slot = 'dongpian:api-key:v1';
export const preview =
  'feed/home?cards=12&mode=preview&scope=public&sections=6';

function storageKey() {
  const password = process.env.PASSWORD;
  if (
    !password ||
    (process.env.NEXT_PUBLIC_STORAGE_TYPE || 'localstorage') === 'localstorage'
  )
    throw new Error('数据库未启用');
  return Buffer.from(hkdfSync('sha256', password, '', slot, 32));
}

export async function readKey() {
  const secret = storageKey();
  const stored = await db.getGlobalValue(slot);
  if (!stored) return '';
  const bytes = Buffer.from(stored, 'base64');
  const decipher = createDecipheriv(
    'aes-256-gcm',
    secret,
    bytes.subarray(0, 12)
  );
  decipher.setAuthTag(bytes.subarray(12, 28));
  return Buffer.concat([
    decipher.update(bytes.subarray(28)),
    decipher.final(),
  ]).toString();
}

export async function writeKey(key: string) {
  const secret = storageKey();
  if (!key) return db.deleteGlobalValue(slot);
  const iv = randomBytes(12);
  const cipher = createCipheriv('aes-256-gcm', secret, iv);
  const data = Buffer.concat([cipher.update(key, 'utf8'), cipher.final()]);
  await db.setGlobalValue(
    slot,
    Buffer.concat([iv, cipher.getAuthTag(), data]).toString('base64')
  );
}

// Match the native client's encoded queries. Never sign arbitrary URLs or headers.
const reads = [
  /^feed\/home\?cards=12&(?:cursor=[^&]+&mode=page|mode=preview)&scope=public&sections=6$/,
  /^short-drama\/feed\?(?:cursor=[^&]+&)?limit=24&sort=latest$/,
  /^watch-calendar$/,
  /^browse\/catalog\?kind=(movie|series|anime|variety)&limit=24&page=\d+$/,
  /^browse\/catalog\?limit=24&page=\d+&q=[^&]+&query_mode=fast_v3&search_fields=all$/,
  /^catalog\/[\w:~-][\w.:~-]*\/(detail|episodes\?fallback=default&limit=48&offset=\d+)$/,
  /^playback\/resolve\/[\w:~-][\w.:~-]*\?view=compact$/,
  /^danmuku\/episodes\/[\w:~-][\w.:~-]*\/source$/,
];

export function validRequest(path: unknown, body: unknown): path is string {
  if (
    typeof path !== 'string' ||
    path.length > 8192 ||
    /[^\x21-\x7e]|[#\\]/.test(path)
  )
    return false;
  if (path === 'playback/resolve-line?view=compact') {
    return (
      !!body &&
      typeof body === 'object' &&
      Object.keys(body).length === 1 &&
      'ticket' in body &&
      typeof body.ticket === 'string' &&
      /^[\x21-\x7e]{1,16384}$/.test(body.ticket)
    );
  }
  return body == null && reads.some((pattern) => pattern.test(path));
}

export async function limitedJSON(message: Request | Response, limit = 32768) {
  const reader = message.body?.getReader();
  if (!reader) throw new Error('无数据');
  const chunks: Uint8Array[] = [];
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    limit -= value.length;
    if (limit < 0) {
      await reader.cancel();
      throw new Error('数据过大');
    }
    chunks.push(value);
  }
  return JSON.parse(Buffer.concat(chunks).toString());
}

export async function requestSource(key: string, path: string, body?: unknown) {
  if (!validRequest(path, body)) throw new Error('请求无效');
  const url = new URL('https://www.dongpian.ai/v1/' + path);
  const method = body ? 'POST' : 'GET';
  const time = String(Date.now());
  const nonce = randomBytes(16).toString('hex');
  const signature = createHmac('sha256', key)
    .update([method, url.pathname + url.search, time, nonce].join('\n'))
    .digest('hex');
  const response = await fetch(url, {
    method,
    cache: 'no-store',
    redirect: 'error',
    signal: AbortSignal.timeout(12000),
    headers: {
      Accept: 'application/json',
      ...(body ? { 'Content-Type': 'application/json' } : {}),
      'X-AI-Movie-Site-Host': url.host,
      'X-AI-Movie-Timestamp': time,
      'X-AI-Movie-Nonce': nonce,
      'X-AI-Movie-Signature': signature,
      'X-AI-Movie-Client-Name': 'GoTube',
      'X-AI-Movie-Protocol-Version': '2026-07-05.library-v2.playback-v1',
    },
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!response.ok) {
    const error = await limitedJSON(response, 8192).catch(() => null);
    if (
      response.status === 401 ||
      error?.error?.code === 'invalid_request_signature'
    )
      return { status: 424 };
    return { status: response.status === 403 ? 403 : 502 };
  }
  const data = await limitedJSON(response, 8 << 20);
  if (!data || typeof data !== 'object' || Array.isArray(data) || data.error)
    return { status: 502 };
  return { status: 200, data };
}
