import { getAvailableApiSites } from '@/lib/config';
import { db } from '@/lib/db';
import { kindOf } from './box-config';

// Export and catalog requests both check the current user, block list and subscription.
export async function tvboxExportAccess(token: string | null) {
  if (process.env.ENABLE_TVBOX_SUBSCRIBE !== 'true') {
    return { status: 403, error: '订阅功能未开启' } as const;
  }
  if (!token) return { status: 401, error: '缺少订阅凭证' } as const;
  let username: string | undefined;
  if (token !== process.env.TVBOX_SUBSCRIBE_TOKEN) {
    username = (await db.getUsernameByTvboxToken(token)) || undefined;
    if (!username) return { status: 401, error: '无效的订阅凭证' } as const;
    const user = await db.getUserInfoV2(username);
    if (!user || user.banned)
      return { status: 403, error: '订阅不可用' } as const;
  }
  const blocked = new Set(
    (process.env.TVBOX_BLOCKED_SOURCES || '')
      .split(',')
      .map((key) => key.trim())
  );
  const sites = (await getAvailableApiSites(username)).filter(
    (site) =>
      !blocked.has(site.key) &&
      ['cms', 'xml', 't4'].includes(kindOf(site) || '')
  );
  return { status: 200, username, sites, token } as const;
}
