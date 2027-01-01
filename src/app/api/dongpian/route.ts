import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import {
  limitedJSON,
  readKey,
  requestSource,
  validRequest,
} from '@/lib/server/dongpian';

export const runtime = 'nodejs';

function reply(status: number, data: object = { error: '片源不可用' }) {
  return NextResponse.json(data, {
    status,
    headers: { 'Cache-Control': 'private, no-store' },
  });
}

export async function POST(request: NextRequest) {
  if (
    (process.env.NEXT_PUBLIC_STORAGE_TYPE || 'localstorage') === 'localstorage'
  )
    return reply(404);
  if (!getAuthInfoFromCookie(request)?.username) return reply(401);
  const input = await limitedJSON(request).catch(() => null);
  if (!validRequest(input?.path, input?.body)) return reply(400);
  const key = await readKey().catch(() => null);
  if (key === null) return reply(424);
  if (!key) return reply(404);
  try {
    const result = await requestSource(key, input.path, input.body);
    return reply(result.status, result.data);
  } catch {
    return reply(502);
  }
}
