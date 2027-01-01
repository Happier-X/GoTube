import { NextRequest, NextResponse } from 'next/server';

import { getConfig } from '@/lib/config';
import { activeLiveSources } from '@/lib/tvbox-policy';
import { pastedBox } from '@/lib/tvbox';
import { kindOf } from '@/lib/server/box-config';
import { tvboxExportAccess } from '@/lib/server/tvbox-export';
import { getCachedLiveChannels } from '@/lib/live';
import { hasFeaturePermission } from '@/lib/permissions';

export const runtime = 'nodejs';

/**
 * TVBOX订阅API
 * 根据视频源和直播源生成TVBOX订阅
 * 支持全局token（管理员）和用户token（普通用户）
 */
export async function GET(request: NextRequest) {
  try {
    const { searchParams } = request.nextUrl;
    const access = await tvboxExportAccess(searchParams.get('token'));
    if (access.status !== 200)
      return NextResponse.json(
        { error: access.error },
        { status: access.status }
      );
    const { sites, username, token } = access;
    const adFilter = searchParams.get('adFilter') === 'true';
    const yellowFilter = searchParams.get('yellowFilter') === 'true';
    const config = await getConfig();
    // 获取直播源
    const canAccessLive = !username
      ? true
      : await hasFeaturePermission(username, 'live');
    const liveConfig = canAccessLive ? activeLiveSources(config) : [];
    const listKey = searchParams.get('playlist');
    if (listKey) {
      const source = liveConfig.find(
        (s) => s.key === listKey && pastedBox(s.url)
      );
      if (!source) return new NextResponse(null, { status: 404 });
      const list = await getCachedLiveChannels(source.key);
      if (!list) return new NextResponse(null, { status: 404 });
      const lines = list.channels.map(
        (c) => '#EXTINF:-1,' + c.name.replace(/[\r\n]/g, ' ') + '\n' + c.url
      );
      return new NextResponse('#EXTM3U\n' + lines.join('\n') + '\n', {
        headers: {
          'Content-Type': 'application/vnd.apple.mpegurl',
          'Cache-Control': 'private, no-store',
        },
      });
    }

    const baseUrl = new URL(process.env.SITE_BASE || request.nextUrl.origin)
      .origin;

    const tvboxSubscription = {
      // 站点配置
      spider: `${baseUrl}/tvbox/custom_spider.jar`,
      wallpaper: '',

      // 视频源站点 - 根据 adFilter 参数决定是否使用代理
      sites: sites.map((site) => {
        const kind = kindOf(site);
        const params = new URLSearchParams({
          token,
          source: site.key,
          adFilter: String(adFilter),
          yellowFilter: String(yellowFilter),
        });
        return {
          key: site.key,
          name: site.name,
          type: kind === 't4' ? 4 : kind === 'xml' ? 0 : 1,
          api:
            kind === 'cms' && (adFilter || yellowFilter)
              ? baseUrl + '/api/tvbox/catalog?' + params
              : site.api,
          searchable: 1,
          quickSearch: 1,
          filterable: 1,
          ext: site.detail || '',
        };
      }),

      // 直播源
      lives: await Promise.all(
        liveConfig.map(async (live) => {
          const url = pastedBox(live.url)
            ? baseUrl +
              '/api/tvbox/subscribe?' +
              new URLSearchParams({ token, playlist: live.key })
            : live.url;
          try {
            const liveChannels = await getCachedLiveChannels(live.key);
            return {
              name: live.name,
              type: 0,
              url,
              epg: live.epg || liveChannels?.epgUrl || '',
              logo: '',
            };
          } catch (error) {
            return {
              name: live.name,
              type: 0,
              playerType: 1,
              url,
              epg: live.epg || '',
              logo: '',
            };
          }
        })
      ),

      // 解析器
      parses: [],

      // 规则
      rules: [],

      // 广告配置
      ads: [],
    };

    return NextResponse.json(tvboxSubscription, {
      headers: {
        'Content-Type': 'application/json; charset=utf-8',
        'Cache-Control': 'no-cache, no-store, must-revalidate',
      },
    });
  } catch {
    return NextResponse.json({ error: '生成订阅失败' }, { status: 500 });
  }
}
