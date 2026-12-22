'use client';

import { Menu, Play } from 'lucide-react';
import Link from 'next/link';
import { useEffect, useState } from 'react';

import { CinemaNavItems, useCinemaNavigation } from './CinemaNavigation';
import { useSite } from './SiteProvider';

interface SidebarProps {
  entries: ReturnType<typeof useCinemaNavigation>['entries'];
  onSettings: () => void;
  settingsOpen: boolean;
}

// Shared runtime configuration is provided by the root layout.
declare global {
  interface Window {
    RUNTIME_CONFIG?: {
      EnableComments?: boolean;
      RecommendationDataSource?: string;
      LIVE_ENABLED?: boolean;
      WEB_LIVE_ENABLED?: boolean;
      ADVANCED_RECOMMENDATION_ENABLED?: boolean;
      CUSTOM_CATEGORIES?: unknown[];
      [key: string]: unknown;
    };
  }
}

export default function Sidebar({ entries, onSettings, settingsOpen }: SidebarProps) {
  const { siteName } = useSite();
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    document.documentElement.dataset.sidebarCollapsed = 'true';
    setExpanded(localStorage.getItem('sidebarCollapsed') === 'false');
    return () => { delete document.documentElement.dataset.sidebarCollapsed; };
  }, []);

  const toggle = () => {
    const next = !expanded;
    setExpanded(next);
    localStorage.setItem('sidebarCollapsed', String(!next));
  };

  return (
    <div className='cinema-rail-offset'>
      <aside className='cinema-sidebar' data-sidebar data-pinned={expanded}>
        <div className='cinema-sidebar-header'>
          <Link href='/' className='cinema-brand' aria-label={siteName}>
            <span className='cinema-brand-mark' aria-hidden='true'><Play size={15} fill='currentColor' /></span>
            <span className='cinema-rail-brand-name'>{siteName}</span>
          </Link>
          <button
            type='button'
            onClick={toggle}
            className='cinema-sidebar-toggle'
            aria-pressed={expanded}
            aria-label={expanded ? '取消固定菜单' : '固定展开菜单'}
            title={expanded ? '取消固定菜单' : '固定展开菜单'}
          >
            <Menu size={18} aria-hidden='true' />
          </button>
        </div>
        <nav className='cinema-sidebar-nav' aria-label='主导航'>
          <CinemaNavItems entries={entries} compact onSettings={onSettings} settingsOpen={settingsOpen} />
        </nav>
      </aside>
    </div>
  );
}
