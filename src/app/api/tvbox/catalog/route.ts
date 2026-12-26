import { NextRequest, NextResponse } from 'next/server';

import { parseJsonLosslessIntegers } from '@/lib/json';
import { kindOf } from '@/lib/server/box-config';
import { boxQuery } from '@/lib/server/box-vod';
import { tvboxExportAccess } from '@/lib/server/tvbox-export';
import { yellowWords } from '@/lib/yellow';

export const runtime = 'nodejs';

type Entry = {
  type_name?: string;
  vod_name?: string;
  vod_content?: string;
  vod_remarks?: string;
  vod_play_url?: string;
};
type Catalog = { list?: Entry[]; class?: Entry[] };

function allowed(item: Entry) {
  const text = [
    item.type_name,
    item.vod_name,
    item.vod_content,
    item.vod_remarks,
  ]
    .join(' ')
    .toLowerCase();
  return !yellowWords.some((word) => text.includes(word.toLowerCase()));
}

function rewriteHls(value: string, source: string, origin: string) {
  return value
    .split('$$$')
    .map((line) =>
      line
        .split('#')
        .map((episode) => {
          const fields = episode.split('$');
          const index = fields.length > 1 ? 1 : 0;
          const url = fields[index];
          if (!/^https?:\/\//i.test(url) || !/\.m3u8(?:[?&]|$)/i.test(url))
            return episode;
          const query = new URLSearchParams({ url, source });
          const token = process.env.NEXT_PUBLIC_PROXY_M3U8_TOKEN;
          if (token) query.set('token', token);
          fields[index] = origin + '/api/proxy-m3u8?' + query;
          return fields.join('$');
        })
        .join('#')
    )
    .join('$$$');
}

export async function GET(request: NextRequest) {
  try {
    const { searchParams } = request.nextUrl;
    if (searchParams.has('api') || !searchParams.get('source'))
      return NextResponse.json(
        { error: '请使用 TVBox 订阅中的片源' },
        { status: 400 }
      );
    const access = await tvboxExportAccess(searchParams.get('token'));
    if (access.status !== 200)
      return NextResponse.json(
        { error: access.error },
        { status: access.status }
      );
    const site = access.sites.find((s) => s.key === searchParams.get('source'));
    if (!site || kindOf(site) !== 'cms')
      return NextResponse.json({ error: '片源不可用' }, { status: 403 });
    // Never forward the subscription credential or override upstream connection parameters.
    const params: Record<string, string> = {};
    for (const key of [
      'ac',
      'pg',
      't',
      'ids',
      'wd',
      'h',
      'class',
      'limit',
      'year',
      'area',
      'lang',
      'by',
      'order',
    ]) {
      const value = searchParams.get(key);
      if (value !== null) params[key] = value;
    }
    const data = parseJsonLosslessIntegers<Catalog>(
      await boxQuery(site, params, 15000)
    );
    if (searchParams.get('yellowFilter') === 'true') {
      if (Array.isArray(data.class)) data.class = data.class.filter(allowed);
      if (Array.isArray(data.list)) data.list = data.list.filter(allowed);
    }
    if (searchParams.get('adFilter') === 'true' && Array.isArray(data.list)) {
      const origin = new URL(process.env.SITE_BASE || request.nextUrl.origin)
        .origin;
      for (const entry of data.list) {
        if (typeof entry.vod_play_url === 'string')
          entry.vod_play_url = rewriteHls(entry.vod_play_url, site.key, origin);
      }
    }
    return NextResponse.json(data, {
      headers: { 'Cache-Control': 'private, no-store' },
    });
  } catch {
    return NextResponse.json({ error: 'TVBox 目录暂不可用' }, { status: 502 });
  }
}
