/* eslint-disable @typescript-eslint/no-explicit-any,no-console */

import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';

import { getDuanjuSources } from '@/lib/duanju';

export const runtime = 'nodejs';
export const dynamic = 'force-dynamic';

/**
 * 获取包含短剧分类的视频源列表
 */
export async function GET(request: NextRequest) {
  const user = getAuthInfoFromCookie(request)?.username;
  if (!user) return NextResponse.json({ error: '未登录' }, { status: 401 });
  try {
    const sources = await getDuanjuSources(user);

    return NextResponse.json(
      {
        code: 200,
        message: '获取成功',
        data: sources.map(({ key, name, typeId, typeName }) => ({
          key,
          name,
          typeId,
          typeName,
        })),
      },
      {
        headers: {
          'Cache-Control': 'private, no-store',
        },
      }
    );
  } catch (error) {
    console.error('获取短剧视频源失败:', error);
    return NextResponse.json(
      {
        code: 500,
        message: '获取短剧视频源失败',
        error: (error as Error).message,
      },
      { status: 500 }
    );
  }
}
