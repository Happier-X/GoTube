'use client';

import Link from 'next/link';
import { useSearchParams } from 'next/navigation';
import { Suspense } from 'react';

import { FavoritesPanel } from '@/components/FavoritesPanel';
import PageLayout from '@/components/PageLayout';
import PlayRecordsPanel from '@/components/PlayRecordsPanel';

function Playlist() {
  const search = useSearchParams();
  const favorites = search.get('tab') === 'favorites';
  const special = search.get('special') === '1';
  const historyHref = special ? '/playlist?special=1' : '/playlist';
  const favoritesHref = special ? '/playlist?special=1&tab=favorites' : '/playlist?tab=favorites';

  return (
    <PageLayout activePath='/playlist'>
      <div className='ui-page cinema-library'>
        <h1 className='cinema-search-title'>片单</h1>
        <nav className='cinema-subnav cinema-subnav-inline' aria-label='片单分类'>
          <Link href={historyHref} aria-current={!favorites ? 'page' : undefined}>观看历史</Link>
          <Link href={favoritesHref} aria-current={favorites ? 'page' : undefined}>我的收藏</Link>
        </nav>
        {favorites ? <FavoritesPanel isOpen /> : <PlayRecordsPanel isOpen />}
      </div>
    </PageLayout>
  );
}

export default function PlaylistPage() {
  return <Suspense><Playlist /></Suspense>;
}
