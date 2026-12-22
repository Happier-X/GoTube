'use client';

import { BookMarked, Grid2X2, Home, Radio, Search, Settings, Smartphone } from 'lucide-react';
import Link from 'next/link';
import { usePathname, useSearchParams } from 'next/navigation';
import { useEffect, useState } from 'react';

import { SPECIAL_SOURCE_PATH } from '@/lib/special-source.client';

export function useCinemaNavigation() {
  const pathname = usePathname();
  const search = useSearchParams();
  const specialSearch = pathname === SPECIAL_SOURCE_PATH;
  const specialPlaylist = specialSearch || search.get('special') === '1';
  const [features, setFeatures] = useState({ tv: false, web: false, advanced: false, custom: false });

  useEffect(() => {
    const config = window.RUNTIME_CONFIG;
    setFeatures({
      tv: Boolean(config?.LIVE_ENABLED),
      web: Boolean(config?.WEB_LIVE_ENABLED),
      advanced: Boolean(config?.ADVANCED_RECOMMENDATION_ENABLED),
      custom: Boolean(config?.CUSTOM_CATEGORIES?.length),
    });
  }, []);

  const catalog = [
    { label: '电影', href: '/douban?type=movie' },
    { label: '剧集', href: '/douban?type=tv' },
    { label: '动漫', href: '/douban?type=anime' },
    { label: '综艺', href: '/douban?type=show' },
    { label: '短剧', href: '/duanju' },
    ...(features.advanced ? [{ label: '高级推荐', href: '/advanced-recommendation' }] : []),
    ...(features.custom ? [{ label: '自定义', href: '/douban?type=custom' }] : []),
  ];
  const live = [
    ...(features.tv ? [{ label: '电视直播', href: '/live' }] : []),
    ...(features.web ? [{ label: '网络直播', href: '/web-live' }] : []),
  ];

  const shortDramaActive = pathname === '/duanju' || pathname.startsWith('/duanju/');
  const catalogActive = ['/douban', '/advanced-recommendation'].includes(pathname);
  const liveActive = ['/live', '/web-live'].includes(pathname);
  const searchActive = ['/search', '/source-search', SPECIAL_SOURCE_PATH, '/sp'].includes(pathname);
  const entries = [
    { label: '首页', icon: Home, href: '/', active: pathname === '/' },
    { label: '片库', icon: Grid2X2, href: catalog[0].href, active: catalogActive },
    { label: '搜索', icon: Search, href: specialSearch ? SPECIAL_SOURCE_PATH : '/search', active: searchActive },
    { label: '片单', icon: BookMarked, href: specialPlaylist ? '/playlist?special=1' : '/playlist', active: pathname === '/playlist' },
    { label: '短剧', icon: Smartphone, href: '/duanju', active: shortDramaActive },
    { label: '直播', icon: Radio, href: live[0]?.href, active: liveActive, disabled: live.length === 0 },
    { label: '设置', icon: Settings, href: null, active: false },
  ];
  const tabs = catalogActive || shortDramaActive ? catalog : liveActive && live.length > 1 ? live : [];

  return {
    entries,
    tabs: tabs.map((tab) => {
      const [path, query] = tab.href.split('?');
      const type = new URLSearchParams(query).get('type');
      return { ...tab, active: path === '/duanju' ? shortDramaActive : pathname === path && (!type || (search.get('type') || 'movie') === type) };
    }),
  };
}

export function CinemaNavItems({
  entries,
  onSettings,
  settingsOpen,
  compact,
}: {
  entries: ReturnType<typeof useCinemaNavigation>['entries'];
  onSettings: () => void;
  settingsOpen: boolean;
  compact?: boolean;
}) {
  return <>{entries.map(({ label, icon: Icon, href, active, disabled }) => {
    const content = <><Icon size={20} aria-hidden='true' /><span>{label}</span></>;
    const props = { className: 'cinema-nav-link', title: compact ? label : undefined };

    if (disabled) {
      return <span key={label} {...props} aria-disabled='true' aria-label='直播未启用' title='直播未启用'>{content}</span>;
    }

    return href ? (
      <Link key={label} href={href} {...props} aria-current={active && !settingsOpen ? 'page' : undefined}>
        {content}
      </Link>
    ) : (
      <button key={label} type='button' {...props} aria-haspopup='dialog' aria-expanded={settingsOpen} onClick={onSettings}>
        {content}
      </button>
    );
  })}</>;
}
