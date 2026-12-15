import { NextResponse } from 'next/server';

import { verifyAppHlsTicket } from '@/lib/server/app-hls';
import { proxyVODSegment } from '@/lib/server/vod-segment';

export const runtime = 'nodejs';

export async function GET(request: Request) {
  const { searchParams } = new URL(request.url);
  const url = searchParams.get('url');
  if (!url || !verifyAppHlsTicket('/api/proxy-m3u8/segment', searchParams)) {
    return NextResponse.json({ error: '无效的媒体链接' }, { status: 401 });
  }
  try {
    return await proxyVODSegment(url, request, true);
  } catch {
    return NextResponse.json(
      { error: 'Failed to fetch segment' },
      { status: 500 }
    );
  }
}
