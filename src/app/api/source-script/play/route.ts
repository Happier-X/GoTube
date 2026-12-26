import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites } from '@/lib/config';
import { boxPlay } from '@/lib/server/box-vod';
import { EPISODE_RESPONSE_HEADERS } from '@/lib/episode-freshness';
import { appHlsPlaybackURL, appPlaybackAdBlock } from '@/lib/server/app-hls';
import {
  buildScriptSourceValue,
  parseScriptPlayUrlValue,
  parseScriptSourceValue,
  resolveSavedScriptPlayUrl,
} from '@/lib/source-script';

export const runtime = 'nodejs';

/**
 * GET /api/source-script/play?key=xxx&sourceId=xxx&episodeIndex=0&playUrl=base64url&format=json
 * format=json: 返回 JSON 格式（用于 play 页面）
 * 默认: 返回重定向（用于播放器或外部调用）
 */
export async function GET(request: NextRequest) {
  try {
    const authInfo = getAuthInfoFromCookie(request);
    if (!authInfo || !authInfo.username) {
      return NextResponse.json({ error: '未授权' }, { status: 401 });
    }

    const site = new URL(request.url);
    const { searchParams } = site;
    const key = searchParams.get('key');
    const sourceId = searchParams.get('sourceId');
    const episodeIndexRaw = searchParams.get('episodeIndex');
    const playUrlEncoded = searchParams.get('playUrl');
    const format = searchParams.get('format');

    if (
      !key ||
      !sourceId ||
      !episodeIndexRaw ||
      (!playUrlEncoded && !key.startsWith('tvbox:'))
    ) {
      return NextResponse.json({ error: '缺少参数' }, { status: 400 });
    }

    const episodeIndex = Number.parseInt(episodeIndexRaw, 10);
    if (!Number.isInteger(episodeIndex) || episodeIndex < 0) {
      return NextResponse.json(
        { error: '无效的 episodeIndex' },
        { status: 400 }
      );
    }

    if (key.startsWith('tvbox:')) {
      const source = key.slice(6);
      const available = await getAvailableApiSites(
        authInfo.username,
        searchParams.get('special') === '1'
      );
      const api = available.find((s) => s.key === source);
      if (!api)
        return NextResponse.json({ error: '无权使用此源' }, { status: 403 });
      const resolved = await boxPlay(api, sourceId, episodeIndex);
      if (format !== 'json') return NextResponse.redirect(resolved.url);
      const adBlock = appPlaybackAdBlock(request);
      const playbackUrl =
        adBlock === undefined
          ? undefined
          : appHlsPlaybackURL(
              resolved.url,
              site,
              source,
              adBlock,
              !!api.proxyMode,
              resolved.type === 'hls'
            );
      return NextResponse.json(
        { ...resolved, playbackUrl },
        { headers: EPISODE_RESPONSE_HEADERS }
      );
    }

    const playUrl = parseScriptPlayUrlValue(playUrlEncoded || '');
    if (!playUrl) {
      return NextResponse.json({ error: '无效的播放地址' }, { status: 400 });
    }

    const result = await resolveSavedScriptPlayUrl({
      key,
      sourceId,
      episodeIndex,
      playUrl,
    });

    if (!result.url || result.url.trim() === '') {
      throw new Error('获取到的播放链接为空');
    }

    if (format === 'json') {
      const adBlock = appPlaybackAdBlock(request);
      if (adBlock !== undefined) {
        const requestedSource = searchParams.get('source') || '';
        const source =
          parseScriptSourceValue(requestedSource)?.scriptKey === key
            ? requestedSource
            : buildScriptSourceValue(key, sourceId);
        const playbackUrl = appHlsPlaybackURL(
          result.url,
          site,
          source,
          adBlock,
          false,
          result.type === 'hls' || result.type === 'm3u8'
        );
        return NextResponse.json(
          { ...result, playbackUrl },
          { headers: EPISODE_RESPONSE_HEADERS }
        );
      }
      return NextResponse.json(result);
    }

    return NextResponse.redirect(result.url);
  } catch (error) {
    return NextResponse.json(
      { error: (error as Error).message },
      { status: 500 }
    );
  }
}
