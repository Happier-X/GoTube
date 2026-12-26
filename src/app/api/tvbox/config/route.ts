import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';

export const runtime = 'nodejs';

/**
 * 获取TVBOX订阅配置
 */
export async function GET(request: NextRequest) {
  // 验证用户登录
  const authInfo = getAuthInfoFromCookie(request);
  if (!authInfo || !authInfo.username) {
    return NextResponse.json({ error: 'Unauthorized' }, { status: 401 });
  }

  if (authInfo.username !== process.env.USERNAME) {
    return NextResponse.json(
      { error: '仅站长可获取全局订阅' },
      { status: 403 }
    );
  }

  // 检查是否开启订阅功能
  const enableSubscribe = process.env.ENABLE_TVBOX_SUBSCRIBE === 'true';
  const subscribeToken = process.env.TVBOX_SUBSCRIBE_TOKEN;

  if (!enableSubscribe || !subscribeToken) {
    return NextResponse.json(
      {
        enabled: false,
        url: '',
      },
      {
        headers: {
          'Cache-Control': 'no-store',
        },
      }
    );
  }

  // 构建订阅链接
  const searchParams = request.nextUrl.searchParams;
  const adFilter = searchParams.get('adFilter') === 'true'; // 获取去广告参数

  const baseUrl = new URL(process.env.SITE_BASE || request.nextUrl.origin)
    .origin;

  // 构建订阅链接，包含 adFilter 参数
  const subscribeUrl = `${baseUrl}/api/tvbox/subscribe?token=${encodeURIComponent(
    subscribeToken
  )}&adFilter=${adFilter}`;

  return NextResponse.json(
    {
      enabled: true,
      url: subscribeUrl,
    },
    {
      headers: {
        'Cache-Control': 'no-store',
      },
    }
  );
}
