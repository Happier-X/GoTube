import { NextResponse } from 'next/server';

import { buildProxyStreamHeaders } from '@/lib/server/proxy-headers';
import { validateProxyUrlServerSide } from '@/lib/server/ssrf';

export async function proxyVODSegment(
  url: string,
  request: Request,
  signed = false
) {
  const range = request.headers.get('range');
  const headers = {
    'User-Agent':
      'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36',
    Referer: url,
    ...(range ? { Range: range } : {}),
  };
  const response = await fetchVODMedia(
    url,
    { headers, signal: request.signal },
    signed
  );
  if (!response) {
    return NextResponse.json(
      { error: 'Proxy request to local or invalid network is forbidden' },
      { status: 403 }
    );
  }
  if (!response.ok) {
    await response.body?.cancel();
    return NextResponse.json(
      { error: 'Failed to fetch segment' },
      { status: 500 }
    );
  }

  const output = buildProxyStreamHeaders(
    response.headers.get('Content-Type') || 'video/mp2t',
    response.headers.get('content-length')
  );
  const contentRange = response.headers.get('content-range');
  if (contentRange) output.set('Content-Range', contentRange);
  output.set('Accept-Ranges', 'bytes');
  if (signed) output.set('Cache-Control', 'private, no-store');
  return new Response(response.body, {
    status: response.status === 206 ? 206 : 200,
    headers: output,
  });
}

export async function fetchVODMedia(
  url: string,
  init: RequestInit,
  checkRedirects: boolean
) {
  for (let redirects = 0; redirects <= 5; redirects++) {
    if (!(await validateProxyUrlServerSide(url))) return null;
    const response = await fetch(
      url,
      checkRedirects ? { ...init, redirect: 'manual' } : init
    );
    const location = response.headers.get('location');
    if (
      !checkRedirects ||
      !location ||
      ![301, 302, 303, 307, 308].includes(response.status)
    ) {
      return response;
    }
    await response.body?.cancel();
    url = new URL(location, url).href;
  }
  return null;
}
