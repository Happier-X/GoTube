'use client';

import Link from 'next/link';

import type { ShortDramaItem } from '@/lib/short-drama/types';

import ProxyImage from './ProxyImage';

export default function ShortDramaCard({ item }: { item: ShortDramaItem }) {
  const href = `/short-drama/detail?provider=${item.provider}&id=${encodeURIComponent(item.id)}`;
  const providerLabel =
    item.provider === 'dongpian' ? '懂片帝' : item.provider === 'hongguo' ? '红果' : '番茄';

  return (
    <Link href={href} prefetch={false} className='short-drama-card'>
      <div className='short-drama-poster'>
        {item.cover ? (
          <ProxyImage
            originalSrc={item.cover}
            alt={item.title}
            loading='lazy'
            referrerPolicy='no-referrer'
            className='short-drama-poster-img'
          />
        ) : (
          <span className='short-drama-poster-fallback'>{item.title}</span>
        )}
        <span className={`short-drama-badge is-${item.provider}`}>{providerLabel}</span>
        {item.episodeCount ? (
          <span className='short-drama-eps'>{item.episodeCount} 集</span>
        ) : null}
      </div>
      <div className='short-drama-title' title={item.title}>
        {item.title}
      </div>
      {item.subtitle ? (
        <div className='short-drama-sub' title={item.subtitle}>
          {item.subtitle}
        </div>
      ) : null}
    </Link>
  );
}
