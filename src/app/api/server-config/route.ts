/* eslint-disable no-console */

import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie, verifySignature } from '@/lib/auth';
import { getAvailableApiSites, getConfig } from '@/lib/config';
import { getUserFeatureAccess } from '@/lib/permissions';
import { mobileSources } from '@/lib/server/search-plan';
import { listEnabledSourceScripts } from '@/lib/source-script';
import { TOKEN_CONFIG } from '@/lib/token-config';
import { CURRENT_VERSION } from '@/lib/version';

export const runtime = 'nodejs';
export const dynamic = 'force-dynamic'; // 禁用缓存

export async function GET(request: NextRequest) {
  console.log('server-config called: ', request.url);

  const storageType = process.env.NEXT_PUBLIC_STORAGE_TYPE || 'localstorage';

  // 底栏直播入口的公开开关：只暴露布尔值，不泄露频道/密钥配置。
  const publicConfig = await getConfig();
  const liveEnabled = (publicConfig.LiveConfig || []).some(
    (source) => !source.disabled
  );
  const webLiveEnabled = publicConfig.WebLiveEnabled ?? false;
  // This route is public, including for clients discovering sign-in options.
  // Authenticate before exposing any account-specific feature flags.
  const headers = { 'Cache-Control': 'private, no-store' };
  const candidate = getAuthInfoFromCookie(request);
  const now = Date.now();
  const password = process.env.PASSWORD || '';
  let auth = null;
  if (candidate?.username && password) {
    if (storageType === 'localstorage') {
      if (candidate.password === password) auth = candidate;
    } else if (
      candidate.role && candidate.signature &&
      typeof candidate.timestamp === 'number' && Number.isFinite(candidate.timestamp) &&
      candidate.tokenId && candidate.refreshToken && candidate.refreshExpires &&
      now < candidate.refreshExpires &&
      await verifySignature(candidate.username, candidate.role, candidate.timestamp, candidate.signature, password)
    ) {
      if (now - candidate.timestamp <= TOKEN_CONFIG.ACCESS_TOKEN_AGE) {
        auth = candidate;
      } else if (request.headers.has('authorization')) {
        return NextResponse.json({ error: 'Access token expired' }, { status: 401, headers });
      }
    }
  }
  // Signed-in Android clients can skip fetching the full web layout and
  // a second source list. Never include either in public login discovery.
  const params = request.nextUrl.searchParams;
  const mobile = Boolean(auth?.username && params.get('mobile') === '1');
  const direct = mobile && params.get('direct') === '1';
  const [featureAccess, scriptsEnabled, sites] = await Promise.all([
    getUserFeatureAccess(auth?.username),
    storageType === 'localstorage' && !direct
      ? false
      : listEnabledSourceScripts().then((scripts) => scripts.length > 0),
    direct && auth
      ? getAvailableApiSites(auth.username, false, params.get('spider') === '1').catch(() => undefined)
      : undefined,
  ]);
  const plan = sites && mobileSources(sites, publicConfig);
  const Mobile = mobile ? {
    Special: publicConfig.SpecialSourceApis || [],
    Voice: process.env.NEXT_PUBLIC_VOICE_CHAT_STRATEGY || 'webrtc-fallback',
    Categories: storageType === 'localstorage' ? [] : publicConfig.CustomCategories
      .filter((category) => !category.disabled)
      .map(({ name, type, query }) => ({ name: name || '', type, query })),
    Plan: plan && sites ? {
      version: 1,
      ...plan,
      server: scriptsEnabled || !plan.sources.length || plan.sources.length !== sites.length,
    } : undefined,
  } : undefined;
  const canManageOfflineDownload = process.env.NEXT_PUBLIC_ENABLE_OFFLINE_DOWNLOAD === 'true'
    && Boolean(auth?.username && (auth.role === 'owner' || auth.role === 'admin'));
  const manageUsersRole = storageType !== 'localstorage' && auth?.username
    && (auth.role === 'owner' || auth.role === 'admin') ? auth.role : '';
  const canWatchLive = liveEnabled && featureAccess.live;
  const canWatchWebLive = webLiveEnabled && featureAccess.web_live;

  const isLiteMode = process.env.MOONTV_LITE === 'true';

  // Lite 镜像不暴露内置观影室能力，避免前端尝试连接本地 Socket.IO 服务
  // 注意：不要暴露 externalServerAuth 到前端，这是敏感凭据
  const watchRoomConfig = isLiteMode
    ? {
        enabled: false,
        serverType: 'external' as const,
        externalServerUrl: undefined,
      }
    : {
        enabled: process.env.WATCH_ROOM_ENABLED === 'true',
        serverType:
          (process.env.WATCH_ROOM_SERVER_TYPE as 'internal' | 'external') || 'internal',
        externalServerUrl: process.env.WATCH_ROOM_EXTERNAL_SERVER_URL,
      };

  // 如果使用 localStorage，返回默认配置
  if (storageType === 'localstorage') {
    return NextResponse.json({
      Mobile,
      SiteName: process.env.NEXT_PUBLIC_SITE_NAME || 'GoTube',
      Announcement: process.env.ANNOUNCEMENT ||
        '本网站仅提供影视信息搜索服务，所有内容均来自第三方网站。本站不存储任何视频资源，不对任何内容的准确性、合法性、完整性负责。',
      AnnouncementDisplayMode: process.env.ANNOUNCEMENT_DISPLAY_MODE === 'every' ? 'every' : 'once',
      StorageType: 'localstorage',
      TvboxSubscribeEnabled: process.env.ENABLE_TVBOX_SUBSCRIBE === 'true',
      Version: CURRENT_VERSION,
      TVModeEnabled: process.env.ENABLE_TV_MODE !== 'false',
      WatchRoom: watchRoomConfig,
      EnableOfflineDownload: process.env.NEXT_PUBLIC_ENABLE_OFFLINE_DOWNLOAD === 'true',
      DanmakuAutoLoadDefault: true,
      EnableComments: false,
      RecommendationDataSource: 'Mixed',
      AIEnabled: false,
      AIEnableComments: false,
      LiveEnabled: liveEnabled,
      CanManageOfflineDownload: canManageOfflineDownload,
      CanWatchLive: canWatchLive,
      CanWatchWebLive: canWatchWebLive,
      WebLiveEnabled: webLiveEnabled,
      EnableTelegramLogin: Boolean(process.env.TELEGRAM_BOT_TOKEN && process.env.TELEGRAM_BOT_USERNAME && process.env.TELEGRAM_LOGIN_ENABLED !== 'false'),
      TelegramBotUsername: process.env.TELEGRAM_BOT_USERNAME || '',
    }, { headers });
  }

  const config = publicConfig;
  const result = {
    Mobile,
    SiteName: config.SiteConfig.SiteName,
    TMDBImageBaseUrl: config.SiteConfig.TMDBImageBaseUrl || 'https://image.tmdb.org',
    Announcement: config.SiteConfig.Announcement || '',
    AnnouncementDisplayMode: config.SiteConfig.AnnouncementDisplayMode === 'every' ? 'every' : 'once',
    StorageType: storageType,
    TvboxSubscribeEnabled: process.env.ENABLE_TVBOX_SUBSCRIBE === 'true',
    Version: CURRENT_VERSION,
    TVModeEnabled: process.env.ENABLE_TV_MODE !== 'false',
    WatchRoom: watchRoomConfig,
    EnableOfflineDownload: process.env.NEXT_PUBLIC_ENABLE_OFFLINE_DOWNLOAD === 'true',
    EnableRegistration: config.SiteConfig.EnableRegistration || false,
    RequireRegistrationInviteCode: config.SiteConfig.RequireRegistrationInviteCode || false,
    RegistrationRequireTurnstile: config.SiteConfig.RegistrationRequireTurnstile || false,
    LoginRequireTurnstile: config.SiteConfig.LoginRequireTurnstile || false,
    TurnstileSiteKey: config.SiteConfig.TurnstileSiteKey || '',
    EnableOIDCLogin: config.SiteConfig.EnableOIDCLogin || false,
    EnableOIDCRegistration: config.SiteConfig.EnableOIDCRegistration || false,
    OIDCButtonText: config.SiteConfig.OIDCButtonText || '',
    EnableTelegramLogin: Boolean(
      config.TelegramConfig?.enabled &&
      config.TelegramConfig?.loginEnabled &&
      (config.TelegramConfig?.botToken || process.env.TELEGRAM_BOT_TOKEN) &&
      (config.TelegramConfig?.botUsername || process.env.TELEGRAM_BOT_USERNAME)
    ),
    TelegramBotUsername: config.TelegramConfig?.botUsername || process.env.TELEGRAM_BOT_USERNAME || '',
    DanmakuAutoLoadDefault: config.SiteConfig.DanmakuAutoLoadDefault !== false,
    RecommendationDataSource:
      config.SiteConfig.RecommendationDataSource === 'Douban' ||
      config.SiteConfig.RecommendationDataSource === 'TMDB'
        ? config.SiteConfig.RecommendationDataSource
        : 'Mixed',
    EnableComments: config.SiteConfig.EnableComments === true,
    LiveEnabled: liveEnabled,
    ManageUsersRole: manageUsersRole,
    CanManageOfflineDownload: canManageOfflineDownload,
    CanWatchLive: canWatchLive,
    CanWatchWebLive: canWatchWebLive,
    WebLiveEnabled: webLiveEnabled,
    loginBackgroundImage: config.ThemeConfig?.loginBackgroundImage || '',
    registerBackgroundImage: config.ThemeConfig?.registerBackgroundImage || '',
    homeBackgroundImage: config.ThemeConfig?.homeBackgroundImage || '',
    progressThumbType: config.ThemeConfig?.progressThumbType || 'default',
    loadingStyle: config.ThemeConfig?.loadingStyle || 'talisman',
    rateBadgeStyle: config.ThemeConfig?.rateBadgeStyle || 'flag',
    progressThumbPresetId: config.ThemeConfig?.progressThumbPresetId || '',
    progressThumbCustomUrl: config.ThemeConfig?.progressThumbCustomUrl || '',
    // AI配置（只暴露功能开关，不暴露API密钥等敏感信息）
    AdvancedRecommendationEnabled: scriptsEnabled,
    AIEnabled: config.AIConfig?.Enabled || false,
    AIEnableComments: Boolean(
      featureAccess.ai_ask && config.AIConfig?.Enabled && config.AIConfig.EnableAIComments
    ),
    AIEnableHomepageEntry: config.AIConfig?.EnableHomepageEntry || false,
    AIEnableVideoCardEntry: config.AIConfig?.EnableVideoCardEntry || false,
    AIEnablePlayPageEntry: config.AIConfig?.EnablePlayPageEntry || false,
    AIDefaultMessageNoVideo: config.AIConfig?.DefaultMessageNoVideo || '',
    AIDefaultMessageWithVideo: config.AIConfig?.DefaultMessageWithVideo || '',
  };
  return NextResponse.json(result, { headers });
}
