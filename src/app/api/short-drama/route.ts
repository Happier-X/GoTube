/* eslint-disable @typescript-eslint/no-explicit-any, no-console */

import { NextRequest, NextResponse } from 'next/server';

import * as dongpian from '@/lib/short-drama/dongpian';
import * as fanqie from '@/lib/short-drama/fanqie';
import * as hongguo from '@/lib/short-drama/hongguo';

export const runtime = 'nodejs';
export const dynamic = 'force-dynamic';

const errorMessage = (error: unknown) => {
  if (error && typeof error === 'object') {
    const record = error as { message?: string; code?: string; retryAfterMs?: number };
    if (record.code === 'RATE_LIMITED') {
      return '短剧数据源请求过于频繁，请稍后重试';
    }
    if (record.code === 'ANONYMOUS_LIMITED') {
      return '短剧数据源暂时限制了匿名访问，请稍后重试';
    }
    if (record.message) return record.message;
  }
  return '短剧数据获取失败';
};

export async function GET(request: NextRequest) {
  const params = request.nextUrl.searchParams;
  const action = params.get('action') || 'feed';
  const provider = params.get('provider') || 'hongguo';
  const cursor = params.get('cursor') || undefined;

  try {
    if (action === 'status') {
      return NextResponse.json({
        code: 200,
        data: {
          providers: {
            dongpian: { available: true, label: '懂片帝' },
            hongguo: { available: true, label: '红果' },
            fanqie: { available: fanqie.isConfigured(), label: '番茄' },
          },
        },
      });
    }

    if (action === 'feed') {
      const data =
        provider === 'dongpian'
          ? await dongpian.feed({ sort: params.get('sort') || 'hot', cursor })
          : provider === 'fanqie'
            ? await fanqie.feed(cursor)
            : await hongguo.feed(cursor);
      return NextResponse.json({ code: 200, data });
    }

    if (action === 'rank') {
      const data = await hongguo.rank({
        content: params.get('content') || undefined,
        board: params.get('board') || undefined,
        cursor,
      });
      return NextResponse.json({ code: 200, data });
    }

    if (action === 'filters') {
      const data = await hongguo.filterPanel(params.get('genre') || undefined);
      return NextResponse.json({ code: 200, data });
    }

    if (action === 'filter') {
      if (provider === 'dongpian') {
        const page = parseInt(cursor || '1', 10) || 1;
        const data = await dongpian.browse({
          page,
          limit: 24,
          area: params.get('area') || undefined,
          year: params.get('year') || undefined,
          sort: params.get('sort') || undefined,
        });
        return NextResponse.json({ code: 200, data });
      }
      let selections: Record<string, string[]> = {};
      try {
        const parsed = JSON.parse(params.get('selections') || '{}');
        if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
          selections = parsed;
        }
      } catch {
        selections = {};
      }
      const data = await hongguo.filter(selections, cursor);
      return NextResponse.json({ code: 200, data });
    }

    if (action === 'search') {
      const query = (params.get('q') || '').trim();
      if (!query) {
        return NextResponse.json({ code: 200, data: { items: [], hasMore: false } });
      }
      const data =
        provider === 'dongpian'
          ? await dongpian.search(query, cursor)
          : provider === 'fanqie'
            ? await fanqie.search(query, cursor)
            : await hongguo.search(query, cursor);
      return NextResponse.json({ code: 200, data });
    }

    if (action === 'detail') {
      const id = params.get('id') || '';
      if (!id) {
        return NextResponse.json({ code: 400, error: '缺少短剧 ID' }, { status: 400 });
      }
      const data =
        provider === 'dongpian'
          ? await dongpian.detail(id)
          : provider === 'fanqie'
            ? await fanqie.detail(id)
            : await hongguo.detail(id);
      return NextResponse.json({ code: 200, data });
    }

    if (action === 'playback') {
      if (provider !== 'dongpian') {
        return NextResponse.json(
          { code: 400, error: '当前短剧源暂未开放网页播放' },
          { status: 400 }
        );
      }
      const token = params.get('token') || '';
      const id = params.get('id') || '';
      if (!token) {
        return NextResponse.json({ code: 400, error: '缺少分集播放标识' }, { status: 400 });
      }
      const data = await dongpian.playback(token, id);
      return NextResponse.json({ code: 200, data });
    }

    return NextResponse.json({ code: 400, error: '不支持的短剧操作' }, { status: 400 });
  } catch (error) {
    console.error('[short-drama]', action, provider, error);
    return NextResponse.json(
      { code: 500, error: errorMessage(error) },
      { status: 500 }
    );
  }
}
