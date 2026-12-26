/* eslint-disable @typescript-eslint/no-explicit-any,no-console */

import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';

import { getConfig } from '@/lib/config';
import { getDuanjuSources, isDuanjuTypeName } from '@/lib/duanju';
import { boxCategories } from '@/lib/server/box-vod';
import { yellowWords } from '@/lib/yellow';

export const runtime = 'nodejs';
export const dynamic = 'force-dynamic';

export async function GET(request: NextRequest) {
  const user = getAuthInfoFromCookie(request)?.username;
  if (!user) return NextResponse.json({ error: '未登录' }, { status: 401 });
  const { searchParams } = new URL(request.url);
  const sourceKey = searchParams.get('source');

  if (!sourceKey) {
    return NextResponse.json(
      { code: 400, message: '缺少参数: source', data: [] },
      { status: 400 }
    );
  }

  try {
    const sources = await getDuanjuSources(user);
    const targetSource = sources.find((source) => source.key === sourceKey);

    if (!targetSource) {
      return NextResponse.json(
        { code: 404, message: `未找到TVBox 短剧源: ${sourceKey}`, data: [] },
        { status: 404 }
      );
    }

    const [allClasses, config] = await Promise.all([
      boxCategories(targetSource),
      getConfig(),
    ]);
    const duanjuIds = new Set(
      allClasses
        .filter((item) => isDuanjuTypeName(item.name))
        .map((item) => item.id)
    );
    const categories = allClasses.filter(
      ({ id, pid, name }) =>
        (duanjuIds.has(id) || duanjuIds.has(pid)) &&
        (config.SiteConfig.DisableYellowFilter ||
          !yellowWords.some((word) => name.includes(word)))
    );
    const defaultCategory = categories[0] || null;

    return NextResponse.json(
      { code: 200, message: '获取成功', data: categories, defaultCategory },
      {
        headers: {
          'Cache-Control': 'private, no-store',
        },
      }
    );
  } catch (error) {
    console.error('获取短剧分类失败:', error);
    return NextResponse.json(
      {
        code: 500,
        message: '获取短剧分类失败',
        data: [],
        error: (error as Error).message,
      },
      { status: 500 }
    );
  }
}
