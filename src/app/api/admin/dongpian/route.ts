import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import {
  limitedJSON,
  preview,
  readKey,
  requestSource,
  writeKey,
} from '@/lib/server/dongpian';

export const runtime = 'nodejs';

function reply(value: object, status = 200) {
  return NextResponse.json(value, {
    status,
    headers: { 'Cache-Control': 'private, no-store' },
  });
}

function checkOwner(request: NextRequest) {
  const user = getAuthInfoFromCookie(request)?.username;
  if (!user || user !== process.env.USERNAME)
    return reply({ error: '仅站长可管理懂片帝' }, 403);
  if (
    (process.env.NEXT_PUBLIC_STORAGE_TYPE || 'localstorage') === 'localstorage'
  )
    return reply({ error: '需要数据库存储模式' }, 400);
}

export async function GET(request: NextRequest) {
  const denied = checkOwner(request);
  if (denied) return denied;
  try {
    return reply({ configured: !!(await readKey()) });
  } catch {
    return reply({ error: '无法读取授权，请检查数据库或重新配置' }, 500);
  }
}

export async function POST(request: NextRequest) {
  const denied = checkOwner(request);
  if (denied) return denied;
  if (request.headers.get('content-type')?.split(';')[0] !== 'application/json')
    return reply({ error: '请求格式错误' }, 400);
  const input = await limitedJSON(request).catch(() => null);
  const key = typeof input?.key === 'string' ? input.key.trim() : '';
  if (input?.action === 'save' && /^[!-~]{1,4096}$/.test(key)) {
    const result = await requestSource(key, preview).catch(() => null);
    if (
      !result?.data ||
      ![result.data.sections, result.data.cards, result.data.items].some(
        Array.isArray
      )
    )
      return reply(
        { error: '验证失败，请检查签名密钥、服务器时间和网络。原配置未改动。' },
        422
      );
  } else if (input?.action !== 'remove')
    return reply({ error: '请输入有效的签名密钥' }, 400);
  try {
    const next = input.action === 'remove' ? '' : key;
    await writeKey(next);
    if ((await readKey()) !== next) throw new Error();
    return reply({ configured: !!next });
  } catch {
    return reply({ error: '保存失败，请检查数据库配置' }, 500);
  }
}
