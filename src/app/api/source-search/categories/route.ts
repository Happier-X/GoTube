import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites, getConfig } from '@/lib/config';
import { boxCategories } from '@/lib/server/box-vod';
import { yellowWords } from '@/lib/yellow';

export const runtime = 'nodejs';

export async function GET(request: NextRequest) {
  const authInfo = getAuthInfoFromCookie(request);
  if (!authInfo || !authInfo.username) {
    return NextResponse.json({ error: 'Unauthorized' }, { status: 401 });
  }

  const { searchParams } = new URL(request.url);
  const sourceKey = searchParams.get('source');
  const specialOnly = searchParams.get('special') === '1';

  if (!sourceKey) {
    return NextResponse.json({ error: '缺少参数: source' }, { status: 400 });
  }

  try {
    const config = await getConfig();
    const apiSites = await getAvailableApiSites(authInfo.username, specialOnly);
    const targetSite = apiSites.find((site) => site.key === sourceKey);

    if (!targetSite) {
      return NextResponse.json(
        { error: `未找到指定的视频源: ${sourceKey}` },
        { status: 404 }
      );
    }

    const categories = (await boxCategories(targetSite)).filter(
      (item) =>
        config.SiteConfig.DisableYellowFilter ||
        !yellowWords.some((word) => item.name.includes(word))
    );
    return NextResponse.json(
      { categories },
      { headers: { 'Cache-Control': 'private, no-store' } }
    );
  } catch (error) {
    console.error('Failed to get categories:', error);
    return NextResponse.json({ error: '获取分类列表失败' }, { status: 500 });
  }
}
