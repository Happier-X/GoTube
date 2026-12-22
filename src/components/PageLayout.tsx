'use client';

import Link from 'next/link';
import { useRouter } from 'next/navigation';
import { useEffect, useState } from 'react';

import { BackButton } from './BackButton';
import { useCinemaNavigation } from './CinemaNavigation';
import MobileBottomNav from './MobileBottomNav';
import MobileHeader from './MobileHeader';
import Sidebar from './Sidebar';
import { ThemeToggle } from './ThemeToggle';
import { UpdateNotification } from './UpdateNotification';
import { UserMenu } from './UserMenu';
import { VersionCheckProvider } from './VersionCheckProvider';

interface PageLayoutProps {
  children: React.ReactNode;
  activePath?: string;
  hideNavigation?: boolean; // 控制是否隐藏顶部和底部导航栏
}

const PageLayout = ({ children, activePath = '/', hideNavigation = false }: PageLayoutProps) => {
  const router = useRouter();
  const { entries, tabs } = useCinemaNavigation();
  const [settingsOpen, setSettingsOpen] = useState(false);
  const openSettings = () => setSettingsOpen(true);
  const [backgroundImage, setBackgroundImage] = useState('');
  const shouldShowSharedBackground = !hideNavigation && activePath !== '/play';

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
      <div className='cinema-web relative w-full min-h-screen overflow-hidden' data-fullscreen={hideNavigation}>
        {shouldShowSharedBackground && backgroundImage && (
          <>
            <div
              className='absolute inset-0 pointer-events-none bg-cover bg-center bg-no-repeat opacity-45'
              style={{ backgroundImage: `url(${backgroundImage})` }}
            />
            <div className='absolute inset-0 pointer-events-none bg-white/50 dark:bg-gray-950/50' />
          </>
        )}

        {/* 移动端头部 */}
        {!hideNavigation && (
          <MobileHeader showBackButton={['/play', '/live'].includes(activePath)} />
        )}
        {!hideNavigation && (
          <div className='cinema-toolbar cinema-account-toolbar flex items-center gap-1 rounded-full px-1.5 py-1'>
            <ThemeToggle />
            <UserMenu isSettingsOpen={settingsOpen} setIsSettingsOpen={setSettingsOpen} />
            <UpdateNotification />
          </div>
        )}

        {/* 主要布局容器 */}
        <div className='relative z-10 flex md:grid md:grid-cols-[auto_1fr] w-full min-h-screen md:min-h-auto'>
          {/* 侧边栏 - 桌面端显示，移动端隐藏 */}
          {!hideNavigation && (
            <div className='hidden md:block'>
              <Sidebar entries={entries} onSettings={openSettings} settingsOpen={settingsOpen} />
            </div>
          )}

          {/* 主内容区域 */}
          <div className='relative min-w-0 flex-1 transition-all duration-300'>
            {/* 桌面端左上角返回按钮 */}
            {!hideNavigation && ['/play', '/live'].includes(activePath) && (
              <div className='absolute top-3 left-1 z-20 hidden md:flex'>
                <BackButton />
              </div>
            )}

            {/* 主内容 */}
            <main
              className={hideNavigation ? 'flex-1 min-h-0' : 'flex-1 md:min-h-0 mb-14 md:mb-0 md:mt-0 mt-[calc(3rem+var(--safe-top))]'}
              style={{
                paddingBottom: hideNavigation ? 0 : 'calc(3.5rem + env(safe-area-inset-bottom))',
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

        {/* 移动端底部导航 */}
        {!hideNavigation && (
          <div className='md:hidden'>
            <MobileBottomNav entries={entries} onSettings={openSettings} settingsOpen={settingsOpen} />
          </div>
        )}
      </div>
    </VersionCheckProvider>
  );
};

export default PageLayout;
