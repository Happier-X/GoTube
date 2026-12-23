'use client';

import { Play, Search, Star } from 'lucide-react';
import Link from 'next/link';
import { ReactNode, useEffect, useRef, useState } from 'react';

import ProxyImage from './ProxyImage';

export interface CinemaFeature {
  title: string;
  doubanId?: number;
  tmdbId?: number;
  source?: string;
  vodId?: string;
  isDuanju?: boolean;
  poster?: string;
  backdrop?: string;
  year?: string;
  rate?: string;
  description?: string;
  genres?: string[];
  type?: 'movie' | 'tv';
}

export default function CinemaHero({
  feature,
  loading = false,
  title,
  description,
  children,
  ambientPoster = false,
}: {
  feature?: CinemaFeature;
  loading?: boolean;
  title: string;
  description?: string;
  children?: ReactNode;
  ambientPoster?: boolean;
}) {
  const poster = feature?.poster;
  const [failedBackdrop, setFailedBackdrop] = useState<string>();
  const [portraitImage, setPortraitImage] = useState<string>();
  const backdrop = feature?.backdrop === failedBackdrop ? undefined : feature?.backdrop;
  const picture = backdrop || poster;
  const previousLayerRef = useRef<{ picture: string; className: string }>();
  const [outgoingLayer, setOutgoingLayer] = useState<{ picture: string; className: string }>();
  const portrait = picture === portraitImage || !backdrop;
  const pictureClassName = feature?.backdrop ? 'cinema-backdrop' : 'cinema-backdrop cinema-backdrop-poster';

  useEffect(() => {
    if (!picture) return;
    const previous = previousLayerRef.current;
    if (previous && previous.picture !== picture) {
      setOutgoingLayer(previous);
      previousLayerRef.current = { picture, className: pictureClassName };
      const timer = window.setTimeout(() => setOutgoingLayer(undefined), 650);
      return () => window.clearTimeout(timer);
    }
    previousLayerRef.current = { picture, className: pictureClassName };
  }, [picture, pictureClassName]);
  const params = new URLSearchParams();
  if (feature) {
    if (feature.doubanId) params.set('douban_id', String(feature.doubanId));
    if (feature.tmdbId) params.set('tmdb_id', String(feature.tmdbId));
    if (feature.source) params.set('source', feature.source);
    if (feature.vodId) params.set('id', feature.vodId);
    if (feature.isDuanju) params.set('is_duanju', '1');
    params.set('title', feature.title);
    if (feature.year) params.set('year', feature.year);
    if (feature.type) params.set('type', feature.type);
    if (feature.poster) params.set('poster', feature.poster);
  }

  return (
    <section className='cinema-hero' aria-label={title}>
      {picture && (
        <div className='cinema-hero-art' data-portrait={portrait} aria-hidden='true'>
          {outgoingLayer && (
            <ProxyImage
              key={'outgoing-' + outgoingLayer.picture}
              originalSrc={outgoingLayer.picture}
              alt=''
              loading='eager'
              referrerPolicy='no-referrer'
              className={`${outgoingLayer.className} cinema-backdrop-outgoing`}
            />
          )}
          {portrait && ambientPoster && (
            <ProxyImage key={'ambient-' + picture} originalSrc={picture} alt='' className='cinema-ambient' referrerPolicy='no-referrer' />
          )}
          <ProxyImage
            key={picture}
            originalSrc={picture}
            alt=''
            loading='eager'
            referrerPolicy='no-referrer'
            onLoad={({ currentTarget }) => {
              currentTarget.style.visibility = 'visible';
              if (currentTarget.naturalWidth < currentTarget.naturalHeight) setPortraitImage(picture);
            }}
            onError={({ currentTarget }) => {
              currentTarget.style.visibility = 'hidden';
              if (backdrop && poster && poster !== backdrop) setFailedBackdrop(backdrop);
            }}
            className={pictureClassName}
          />
        </div>
      )}
      <div className='cinema-hero-content' key={feature ? `${feature.title}-${feature.year || ''}` : title}>
        <h1 className='cinema-hero-title'>{feature?.title || title}</h1>
        {(feature?.rate || feature?.year || !!feature?.genres?.length) && (
          <div className='cinema-hero-meta'>
            {feature.rate && <span><Star size={14} fill='currentColor' aria-hidden='true' />{feature.rate}</span>}
            {feature.year && <span>{feature.year}</span>}
            {feature.genres?.map((genre) => <span key={genre}>{genre}</span>)}
          </div>
        )}
        {(feature?.description || (!feature && description)) && (
          <p className='cinema-hero-description'>{feature?.description || description}</p>
        )}
        <div className='cinema-hero-actions'>
          {feature ? (
            <Link className='cinema-button cinema-button-primary' href={`/detail?${params}`} prefetch={false}>
              <Play size={17} fill='currentColor' aria-hidden='true' /> 查看详情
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
