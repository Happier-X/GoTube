import { NextResponse } from 'next/server';

import { verifyAppHlsTicket } from '@/lib/server/app-hls';
import { getConfig } from '@/lib/config';
import { findActiveSource } from '@/lib/tvbox-policy';
import { proxyVODSegment } from '@/lib/server/vod-segment';

export const runtime = 'nodejs';

export async function GET(request: Request) {
  const { searchParams } = new URL(request.url);
  const url = searchParams.get('url');
  if (!url || !verifyAppHlsTicket('/api/proxy-m3u8/segment', searchParams)) {
    return NextResponse.json({ error: '无效的媒体链接' }, { status: 401 });
  }
  try {
    const config = await getConfig();
    if (!findActiveSource(config, config.SourceConfig, searchParams.get('source'))) {
      return NextResponse.json({ error: '订阅源不可用' }, { status: 403 });
    }
    return await proxyVODSegment(url, request, true);
  } catch {
    return NextResponse.json(
      { error: 'Failed to fetch segment' },
      { status: 500 }
    );
  }
}
