import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites } from '@/lib/config';
import { boxPage, boxVideos } from '@/lib/server/box-vod';

export const runtime = 'nodejs';

export async function GET(request: NextRequest) {
  const authInfo = getAuthInfoFromCookie(request);
  if (!authInfo || !authInfo.username) {
    return NextResponse.json({ error: 'Unauthorized' }, { status: 401 });
  }

  const { searchParams } = new URL(request.url);
  const sourceKey = searchParams.get('source');
  const categoryId = searchParams.get('categoryId');
  const page = Number(searchParams.get('page') || '1');
  if (!Number.isSafeInteger(page) || page < 1)
    return NextResponse.json({ error: '页码无效' }, { status: 400 });

  if (!sourceKey) {
    return NextResponse.json({ error: '缺少参数: source' }, { status: 400 });
  }

  if (!categoryId) {
    return NextResponse.json(
      { error: '缺少参数: categoryId' },
      { status: 400 }
    );
  }

  try {
    const specialOnly = request.nextUrl.searchParams.get('special') === '1';
    const apiSites = await getAvailableApiSites(authInfo.username, specialOnly);
    const targetSite = apiSites.find((site) => site.key === sourceKey);

    if (!targetSite) {
      return NextResponse.json(
        { error: `未找到指定的视频源: ${sourceKey}` },
        { status: 404 }
      );
    }

    const data = await boxPage(targetSite, 'category', categoryId, page);
    return NextResponse.json(
      {
        results: boxVideos(targetSite, data.list),
        total: data.total,
        page,
        pageCount: data.pageCount,
      },
      { headers: { 'Cache-Control': 'private, no-store' } }
    );
  } catch (error) {
    console.error('Failed to get videos:', error);
    return NextResponse.json({ error: '获取视频列表失败' }, { status: 500 });
  }
}
