import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites, getConfig } from '@/lib/config';
import { mobilePlan } from '@/lib/server/search-plan';

export const runtime = 'nodejs';

export async function GET(request: NextRequest) {
  const username = getAuthInfoFromCookie(request)?.username;
  if (!username) return NextResponse.json({ error: '未授权' }, { status: 401 });
  const [sites, config] = await Promise.all([
    getAvailableApiSites(
      username,
      false,
      request.nextUrl.searchParams.get('spider') === '1'
    ),
    getConfig(),
  ]);
  return NextResponse.json(
    mobilePlan(sites, config, request.nextUrl.searchParams),
    { headers: { 'Cache-Control': 'private, no-store' } }
  );
}
