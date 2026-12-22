'use client';

import { Play, Search, Star } from 'lucide-react';
import Link from 'next/link';
import { ReactNode } from 'react';

import ProxyImage from './ProxyImage';

export interface CinemaFeature {
  title: string;
  poster?: string;
  backdrop?: string;
  year?: string;
  rate?: string;
  description?: string;
  type?: 'movie' | 'tv';
}

export default function CinemaHero({
  feature,
  loading = false,
  title,
  description,
  children,
}: {
  feature?: CinemaFeature;
  loading?: boolean;
  title: string;
  description?: string;
  children?: ReactNode;
}) {
  const poster = feature?.poster;
  const picture = feature?.backdrop || poster;
  const params = new URLSearchParams();
  if (feature) {
    params.set('title', feature.title);
    if (feature.year) params.set('year', feature.year);
    if (feature.type) params.set('stype', feature.type);
  }

  return (
    <section className='cinema-hero' aria-label={title}>
      {picture && (
        <div className='cinema-hero-art' aria-hidden='true'>
          <ProxyImage
            key={picture}
            originalSrc={picture}
            alt=''
            loading='eager'
            className={feature?.backdrop ? 'cinema-backdrop' : 'cinema-backdrop cinema-backdrop-poster'}
          />
        </div>
      )}
      <div className='cinema-hero-content'>
        <h1 className='cinema-hero-title'>{feature?.title || title}</h1>
        {(feature?.rate || feature?.year) && (
          <div className='cinema-hero-meta'>
            {feature.rate && <span><Star size={14} fill='currentColor' aria-hidden='true' />{feature.rate}</span>}
            {feature.year && <span>{feature.year}</span>}
          </div>
        )}
        {(feature?.description || (!feature && description)) && (
          <p className='cinema-hero-description'>{feature?.description || description}</p>
        )}
        <div className='cinema-hero-actions'>
          {feature ? (
            <Link className='cinema-button cinema-button-primary' href={`/play?${params}`} prefetch={false}>
              <Play size={17} fill='currentColor' aria-hidden='true' /> 立即播放
            </Link>
          ) : (
            <Link className='cinema-button cinema-button-primary' href='/search'>
              <Search size={17} aria-hidden='true' /> 搜索影片
            </Link>
          )}
          {children}
        </div>
        {loading && !feature && <span className='sr-only' role='status'>正在加载影片</span>}
      </div>
    </section>
  );
}
