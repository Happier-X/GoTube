'use client';

import { Search, Settings } from 'lucide-react';
import Link from 'next/link';
import { usePathname, useRouter, useSearchParams } from 'next/navigation';
import { FormEvent, useEffect, useState } from 'react';

import { BackButton } from './BackButton';
import { useCinemaNavigation } from './CinemaNavigation';
import { ThemeToggle } from './ThemeToggle';
import { UpdateNotification } from './UpdateNotification';
import { UserMenu } from './UserMenu';
import { VersionCheckProvider } from './VersionCheckProvider';

interface PageLayoutProps {
  children: React.ReactNode;
  activePath?: string;
  homeLayout?: boolean;
  hideNavigation?: boolean; // 控制是否隐藏顶部和底部导航栏
}

const PageLayout = ({ children, activePath = '/', hideNavigation = false, homeLayout = false }: PageLayoutProps) => {
  const router = useRouter();
  const pathname = usePathname();
  const searchParams = useSearchParams();
  const { entries, tabs } = useCinemaNavigation();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const openSettings = () => setSettingsOpen(true);
  const [searchQuery, setSearchQuery] = useState('');
  const [backgroundImage, setBackgroundImage] = useState('');
  const shouldShowSharedBackground = !hideNavigation && activePath !== '/play';
  const liveEntry = entries.find((entry) => entry.label === '直播');
  const isDouban = pathname === '/douban';
  const activeType = searchParams.get('type') || 'movie';
  const activeCategory = searchParams.get('category');
  const isLivePath = pathname === '/live' || pathname === '/web-live';
  const isPlayOrLive = ['/play', '/live'].includes(activePath);
  const mainNavItems = [
    { label: '首页', href: '/', active: pathname === '/' },
    { label: '电视剧', href: '/douban?type=tv', active: isDouban && activeType === 'tv' && activeCategory !== 'tv_documentary' },
    { label: '电影', href: '/douban?type=movie', active: isDouban && activeType === 'movie' },
    { label: '综艺', href: '/douban?type=show', active: isDouban && activeType === 'show' },
    { label: '动漫', href: '/douban?type=anime', active: isDouban && activeType === 'anime' },
    { label: '纪录片', href: '/douban?type=tv&category=tv_documentary', active: isDouban && activeType === 'tv' && activeCategory === 'tv_documentary' },
    { label: '短剧', href: '/short-drama', active: pathname === '/short-drama' || pathname.startsWith('/short-drama/') || pathname === '/duanju' || pathname.startsWith('/duanju/') },
  ];

  const handleHomeSearch = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const query = searchQuery.trim();
    router.push(query ? `/search?q=${encodeURIComponent(query)}` : '/search');
  };

  useEffect(() => {
    router.prefetch('/search');
    router.prefetch('/play');
  }, [router]);

  useEffect(() => {
    if (typeof window === 'undefined' || !shouldShowSharedBackground) {
      setBackgroundImage('');
      return;
    }

    const homeBg = (
      window as Window & {
        RUNTIME_CONFIG?: {
          HOME_BACKGROUND_IMAGE?: string;
        };
      }
    ).RUNTIME_CONFIG?.HOME_BACKGROUND_IMAGE;
    if (!homeBg) {
      setBackgroundImage('');
      return;
    }

    const urls = homeBg
      .split('\n')
      .map((url: string) => url.trim())
      .filter((url: string) => url !== '');

    if (urls.length === 0) {
      setBackgroundImage('');
      return;
    }

    const randomIndex = Math.floor(Math.random() * urls.length);
    setBackgroundImage(urls[randomIndex]);
  }, [shouldShowSharedBackground]);

  return (
    <VersionCheckProvider>
      <div className='cinema-web relative w-full min-h-screen overflow-hidden' data-fullscreen={hideNavigation} data-home-layout={homeLayout}>
        {shouldShowSharedBackground && backgroundImage && (
          <>
            <div
              className='absolute inset-0 pointer-events-none bg-cover bg-center bg-no-repeat opacity-45'
              style={{ backgroundImage: `url(${backgroundImage})` }}
            />
            <div className='absolute inset-0 pointer-events-none bg-white/50 dark:bg-gray-950/50' />
          </>
        )}

        {!hideNavigation && (
          <header className='cinema-home-topbar'>
            {isPlayOrLive && (
              <div className='cinema-home-back'>
                <BackButton />
              </div>
            )}
            <nav className='cinema-home-main-nav' aria-label='主导航'>
              {mainNavItems.map(({ label, href, active }) => (
                <Link key={label} href={href} aria-current={active ? 'page' : undefined}>{label}</Link>
              ))}
              <Link href={liveEntry?.href || '/live'} aria-current={isLivePath ? 'page' : undefined}>直播</Link>
            </nav>
            <div className='cinema-home-actions'>
              <form className='cinema-home-search' role='search' onSubmit={handleHomeSearch}>
                <Search size={16} aria-hidden='true' />
                <input
                  type='text'
                  value={searchQuery}
                  onChange={(event) => setSearchQuery(event.target.value)}
                  placeholder='搜索影片'
                  aria-label='搜索影片'
                  enterKeyHint='search'
                  autoComplete='off'
                />
              </form>
              <div className='cinema-home-account'>
                <ThemeToggle />
                <UserMenu isSettingsOpen={settingsOpen} setIsSettingsOpen={setSettingsOpen} />
                <UpdateNotification />
                <button
                  type='button'
                  className='cinema-home-icon-button'
                  onClick={openSettings}
                  aria-label='设置'
                  aria-haspopup='dialog'
                  aria-expanded={settingsOpen}
                  title='设置'
                >
                  <Settings size={19} aria-hidden='true' />
                </button>
              </div>
            </div>
          </header>
        )}
        {!hideNavigation && (
          <nav className='cinema-mobile-category-nav scrollbar-hide' aria-label='主导航'>
            {mainNavItems.map(({ label, href, active }) => (
              <Link key={label} href={href} aria-current={active ? 'page' : undefined}>{label}</Link>
            ))}
            <Link href={liveEntry?.href || '/live'} aria-current={isLivePath ? 'page' : undefined}>直播</Link>
          </nav>
        )}

        {/* 主要布局容器 */}
        <div className='relative z-10 flex w-full min-h-screen'>
          {/* 主内容区域 */}
          <div className='relative min-w-0 flex-1'>
            {/* 主内容 */}
            <main
              className={hideNavigation ? 'flex-1 min-h-0' : 'flex-1 md:min-h-0 md:mt-0 mt-[calc(5.5rem+var(--safe-top))]'}
              style={{
                paddingBottom: hideNavigation ? 0 : 'env(safe-area-inset-bottom)',
              }}
            >
              {!hideNavigation && tabs.length > 0 && (
                <nav className='cinema-subnav scrollbar-hide' aria-label={tabs[0].href === '/live' ? '直播分类' : '片库分类'}>
                  {tabs.map(({ href, label, active }) => (
                    <Link key={href} href={href} aria-current={active ? 'page' : undefined}>{label}</Link>
                  ))}
                </nav>
              )}
              {children}
            </main>
          </div>
        </div>

      </div>
    </VersionCheckProvider>
  );
};

export default PageLayout;
