import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { dramaVideos, getDuanjuSources } from '@/lib/duanju';
import { boxCategories } from '@/lib/server/box-vod';
import type { SearchResult } from '@/lib/types';

export const runtime = 'nodejs';
export const dynamic = 'force-dynamic';

function recommendations(data: SearchResult[]) {
  return NextResponse.json(
    { code: 200, message: data.length ? '获取成功' : '暂无短剧视频', data },
    { headers: { 'Cache-Control': 'private, no-store' } }
  );
}

export async function GET(request: NextRequest) {
  const user = getAuthInfoFromCookie(request)?.username;
  if (!user) return NextResponse.json({ error: '未登录' }, { status: 401 });
  const sources = await getDuanjuSources(user);
  for (const site of sources) {
    const categories = await boxCategories(site);
    const children = categories
      .filter((item) => item.pid === site.typeId)
      .map((item) => item.id);
    for (const id of Array.from(new Set([site.typeId, ...children]))) {
      try {
        const { results } = await dramaVideos(site, id, 1);
        if (results.length) return recommendations(results.slice(0, 20));
      } catch {
        // A broken or empty parent category must not hide usable child categories.
      }
    }
  }
  return recommendations([]);
}
