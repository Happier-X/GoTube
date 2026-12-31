import { isPrivateIP, validateProxyUrlServerSide } from '@/lib/server/ssrf';

export function publicHttp(value: unknown, base?: string): string {
  if (
    typeof value !== 'string' ||
    !value.trim() ||
    value.length > 4096 ||
    Array.from(value).some((c) => c.charCodeAt(0) < 32)
  )
    return '';
  try {
    const url = new URL(value.trim(), base);
    const host = url.hostname.toLowerCase().replace(/\.$/, '');
    if (
      !/^https?:$/.test(url.protocol) ||
      url.username ||
      url.password ||
      !host.includes('.') ||
      host.endsWith('.local') ||
      host.endsWith('.localhost') ||
      host.endsWith('.internal') ||
      isPrivateIP(host)
    )
      return '';
    url.hash = '';
    return url.href;
  } catch {
    return '';
  }
}

// Only endpoints selected by the operator in the server environment can
// bypass public DNS checks. Never follow redirects from a bound runtime.
type BoxOptions = {
  form?: URLSearchParams;
  runtime?: boolean;
  noRedirect?: boolean;
  ua?: string;
  timeout?: number;
  signal?: AbortSignal;
  limit?: number;
};
export class BoxAccessError extends Error {}

export async function boxResponse(url: string, opts: BoxOptions = {}) {
  const signal = opts.signal ?? AbortSignal.timeout(opts.timeout ?? 8000);

  for (let hop = 0; hop <= 3; hop++) {
    if (
      !opts.runtime &&
      (!publicHttp(url) ||
        (process.env.BUILD_TARGET !== 'cloudflare' &&
          process.env.CF_PAGES !== '1' &&
          !(await validateProxyUrlServerSide(url))))
    )
      throw new BoxAccessError('地址不可访问或不属于公网');
    const res = await fetch(url, {
      ...(opts.form ? { method: 'POST', body: opts.form } : {}),
      signal,
      redirect: 'manual',
      cache: 'no-store',
      headers: { 'User-Agent': opts.ua || 'okhttp/4.12.0' },
    });
    if (
      !opts.runtime &&
      !opts.form &&
      !opts.noRedirect &&
      res.status >= 300 &&
      res.status < 400
    ) {
      await res.body?.cancel();
      const next = publicHttp(res.headers.get('location'), url);
      if (!next) throw new Error('无效的跳转地址');
      url = next;
      continue;
    }
    if (!res.ok || !res.body) {
      await res.body?.cancel();
      if (opts.noRedirect && res.status >= 300 && res.status < 400)
        throw new BoxAccessError('插件地址不支持重定向');
      throw new Error('请求失败 HTTP ' + res.status);
    }
    return { res, url };
  }
  throw new Error('跳转次数过多');
}

export async function readBox(input: string, opts: BoxOptions = {}) {
  const limit = opts.limit ?? 2 * 1024 * 1024;
  const { res, url } = await boxResponse(input, opts);
  if (!res.body) throw new Error('空响应');
  const reader = res.body.getReader();
  const decoder = new TextDecoder();
  let total = 0,
    text = '';
  for (;;) {
    const { done, value } = await reader.read();
    if (done) break;
    total += value.byteLength;
    if (total > limit) {
      await reader.cancel();
      throw new Error('返回内容过大');
    }
    text += decoder.decode(value, { stream: true });
  }
  return { text: text + decoder.decode(), url };
}
