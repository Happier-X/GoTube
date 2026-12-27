import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites, getConfig } from '@/lib/config';
import { mobileSources } from '@/lib/server/search-plan';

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
  const plan = mobileSources(
    sites,
    config,
    request.nextUrl.searchParams.get('js') === '1'
  );
  const server = plan.sources.length !== sites.length || !plan.sources.length;
  return NextResponse.json(
    { version: 1, ...plan, server },
    { headers: { 'Cache-Control': 'private, no-store' } }
  );
}
