/* eslint-disable no-console */

import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites } from '@/lib/config';

export const runtime = 'nodejs';

// OrionTV 兼容接口
export async function GET(request: NextRequest) {
  const username = getAuthInfoFromCookie(request)?.username;
  if (!username) return NextResponse.json({ error: '未登录' }, { status: 401 });
  try {
    const apiSites = await getAvailableApiSites(username);
    return NextResponse.json(apiSites, {
      headers: { 'Cache-Control': 'private, no-store' },
    });
  } catch (error) {
    return NextResponse.json({ error: '获取资源失败' }, { status: 500 });
  }
}
