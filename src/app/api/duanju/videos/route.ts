/* eslint-disable @typescript-eslint/no-explicit-any,no-console */

import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';

import { dramaVideos, getDuanjuSources } from '@/lib/duanju';

export const runtime = 'nodejs';
export const dynamic = 'force-dynamic';

export async function GET(request: NextRequest) {
  const user = getAuthInfoFromCookie(request)?.username;
  if (!user) return NextResponse.json({ error: '未登录' }, { status: 401 });
  const { searchParams } = new URL(request.url);
  const sourceKey = searchParams.get('source');
  const categoryId = searchParams.get('categoryId');
  const page = Math.max(1, parseInt(searchParams.get('page') || '1', 10) || 1);

  if (!sourceKey) {
    return NextResponse.json(
      { code: 400, message: '缺少参数: source', data: [] },
      { status: 400 }
    );
  }

  if (!categoryId) {
    return NextResponse.json(
      { code: 400, message: '缺少参数: categoryId', data: [] },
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

    const videoData = await dramaVideos(targetSource, categoryId, page);
    const results = videoData.results;

    return NextResponse.json(
      {
        code: 200,
        message: '获取成功',
        data: results,
        total: videoData.total || 0,
        page: videoData.page || page,
        pageCount:
          videoData.pagecount || (results.length > 0 ? page + 1 : page),
      },
      {
        headers: {
          'Cache-Control': 'private, no-store',
        },
      }
    );
  } catch (error) {
    console.error('获取短剧列表失败:', error);
    return NextResponse.json(
      {
        code: 500,
        message: '获取短剧列表失败',
        data: [],
        error: (error as Error).message,
      },
      { status: 500 }
    );
  }
}
