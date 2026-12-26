/* eslint-disable no-console,@typescript-eslint/no-explicit-any */

import { NextResponse } from 'next/server';

import { getConfig } from '@/lib/config';
import { findActiveSource } from '@/lib/tvbox-policy';
import { proxyVODSegment } from '@/lib/server/vod-segment';

export const runtime = 'nodejs';

export async function GET(request: Request) {
  const { searchParams } = new URL(request.url);
  const url = searchParams.get('url');
  const source = searchParams.get('source');

  if (!url) {
    return NextResponse.json({ error: 'Missing url' }, { status: 400 });
  }

  if (!source) {
    return NextResponse.json({ error: 'Missing source' }, { status: 400 });
  }

  const config = await getConfig();
  const videoSource = findActiveSource(config, config.SourceConfig, source);

  if (!videoSource) {
    return NextResponse.json({ error: 'Source not found' }, { status: 404 });
  }

  if (!videoSource.proxyMode) {
    return NextResponse.json(
      { error: 'Proxy mode not enabled for this source' },
      { status: 403 }
    );
  }

  try {
    return await proxyVODSegment(decodeURIComponent(url), request);
  } catch {
    return NextResponse.json(
      { error: 'Failed to fetch segment' },
      { status: 500 }
    );
  }
}
