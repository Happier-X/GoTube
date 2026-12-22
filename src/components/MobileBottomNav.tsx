'use client';

import { CinemaNavItems, useCinemaNavigation } from './CinemaNavigation';

export default function MobileBottomNav({ entries, onSettings, settingsOpen }: {
  entries: ReturnType<typeof useCinemaNavigation>['entries'];
  onSettings: () => void;
  settingsOpen: boolean;
}) {
  return (
    <nav className='cinema-mobile-nav md:hidden' aria-label='主导航'>
      <CinemaNavItems entries={entries} onSettings={onSettings} settingsOpen={settingsOpen} />
    </nav>
  );
}
