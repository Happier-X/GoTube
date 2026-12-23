'use client';

import { ArrowLeft, Loader2, Play, Star } from 'lucide-react';
import { useRouter, useSearchParams } from 'next/navigation';
import { Suspense, useEffect, useMemo, useState } from 'react';

import {
  deleteFavorite,
  getAllPlayRecords,
  isFavorited,
  saveFavorite,
} from '@/lib/db.client';
import type { ShortDramaDetail, ShortDramaEpisode } from '@/lib/short-drama/types';

import PageLayout from '@/components/PageLayout';
import ProxyImage from '@/components/ProxyImage';
import ShortDramaCard from '@/components/ShortDramaCard';

const EPISODE_PAGE_SIZE = 50;

function ShortDramaDetailClient() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const provider = searchParams.get('provider') || 'hongguo';
  const id = searchParams.get('id') || '';

  const [detail, setDetail] = useState<ShortDramaDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [expanded, setExpanded] = useState(false);
  const [rangeStart, setRangeStart] = useState(1);
  const [playNotice, setPlayNotice] = useState('');
  const [reloadKey, setReloadKey] = useState(0);
  const [favorited, setFavorited] = useState(false);
  const [favoriteBusy, setFavoriteBusy] = useState(false);
  const [resumeEpisodeNumber, setResumeEpisodeNumber] = useState<number | null>(null);
  const favoriteId = `${provider}:${id}`;

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');
    setDetail(null);
    setRangeStart(1);
    setExpanded(false);

    const params = new URLSearchParams({ action: 'detail', provider, id });
    fetch(`/api/short-drama?${params.toString()}`)
      .then((response) => response.json())
      .then((result) => {
        if (cancelled) return;
        if (result?.code !== 200) throw new Error(result?.error || '短剧详情加载失败');
        setDetail(result.data);
        setLoading(false);
      })
      .catch((reason) => {
        if (cancelled) return;
        setError(reason instanceof Error ? reason.message : '短剧详情加载失败');
        setLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [provider, id, reloadKey]);

  useEffect(() => {
    let cancelled = false;
    if (!id) {
      setFavorited(false);
      return;
    }
    isFavorited('short-drama', favoriteId)
      .then((value) => {
        if (!cancelled) setFavorited(value);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [favoriteId, id]);

  useEffect(() => {
    let cancelled = false;
    if (!id) {
      setResumeEpisodeNumber(null);
      return;
    }
    getAllPlayRecords()
      .then((records) => {
        if (cancelled) return;
        const record = records[`short-drama+${favoriteId}`];
        setResumeEpisodeNumber(record?.index || null);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [favoriteId, id]);

  const providerLabel =
    provider === 'dongpian' ? '懂片帝' : provider === 'fanqie' ? '番茄' : '红果';
  const episodes = detail?.episodes || [];
  const ranges = useMemo(() => {
    const total = Math.max(1, episodes.length);
    const list: Array<{ from: number; to: number }> = [];
    for (let from = 1; from <= total; from += EPISODE_PAGE_SIZE) {
      list.push({ from, to: Math.min(total, from + EPISODE_PAGE_SIZE - 1) });
    }
    return list;
  }, [episodes.length]);
  const activeRange = ranges.find((range) => range.from === rangeStart) || ranges[0];
  const visibleEpisodes = episodes.filter(
    (episode) => episode.number >= activeRange.from && episode.number <= activeRange.to
  );

  const showNotice = () => {
    setPlayNotice('该短剧源暂未开放网页播放，当前版本先支持浏览、搜索和选集展示。');
  };

  const resumeEpisode = resumeEpisodeNumber
    ? episodes.find((episode) => episode.number === resumeEpisodeNumber && episode.token)
    : undefined;
  const playableEpisode =
    resumeEpisode ||
    episodes.find((episode) => episode.token && episode.playable !== false) ||
    episodes.find((episode) => episode.token);

  const openEpisode = (episode?: ShortDramaEpisode) => {
    if (provider === 'dongpian' && episode?.token) {
      const params = new URLSearchParams({
        provider: 'dongpian',
        id,
        token: episode.token,
        episode: String(episode.number),
        title: detail?.title || '',
      });
      router.push(`/short-drama/play?${params.toString()}`);
      return;
    }
    if (provider === 'dongpian') {
      setPlayNotice('暂未获取到可播放分集，请稍后重试。');
      return;
    }
    showNotice();
  };

  const toggleFavorite = async () => {
    if (!detail || favoriteBusy) return;
    setFavoriteBusy(true);
    try {
      if (favorited) {
        await deleteFavorite('short-drama', favoriteId);
        setFavorited(false);
      } else {
        await saveFavorite('short-drama', favoriteId, {
          title: detail.title,
          source_name:
            provider === 'dongpian'
              ? '懂片帝短剧'
              : provider === 'fanqie'
                ? '番茄短剧'
                : '红果短剧',
          year: '',
          cover: detail.cover || '',
          total_episodes: detail.episodes.length || detail.episodeCount || 1,
          save_time: Date.now(),
        });
        setFavorited(true);
      }
    } catch {
      setPlayNotice('收藏操作失败，请稍后重试。');
    } finally {
      setFavoriteBusy(false);
    }
  };

  return (
    <PageLayout activePath='/short-drama'>
      <main className='cinema-detail short-drama-detail'>
        {detail?.cover ? (
          <div className='cinema-detail-backdrop' aria-hidden='true'>
            <ProxyImage
              originalSrc={detail.cover}
              alt=''
              loading='eager'
              referrerPolicy='no-referrer'
              className='cinema-detail-bg cinema-detail-bg-ambient'
            />
            <div className='cinema-detail-shade' />
          </div>
        ) : (
          <div className='cinema-detail-backdrop cinema-detail-backdrop-fallback' aria-hidden='true'>
            <div className='cinema-detail-shade' />
          </div>
        )}

        <div className='cinema-detail-nav'>
          <button type='button' className='cinema-detail-back' onClick={() => router.back()}>
            <ArrowLeft size={18} aria-hidden='true' />
            返回
          </button>
        </div>

        {loading ? (
          <div className='cinema-detail-loading' role='status'>
            <Loader2 size={22} className='animate-spin' aria-hidden='true' />
            正在加载短剧详情…
          </div>
        ) : error ? (
          <div className='cinema-detail-notice' role='alert'>
            <span>{error}</span>
            <button type='button' onClick={() => setReloadKey((key) => key + 1)}>
              重试
            </button>
          </div>
        ) : detail ? (
          <>
            <div className='cinema-detail-head'>
              <div className='cinema-detail-poster'>
                {detail.cover ? (
                  <ProxyImage
                    originalSrc={detail.cover}
                    alt={detail.title}
                    loading='eager'
                    referrerPolicy='no-referrer'
                    className='cinema-detail-poster-img'
                  />
                ) : (
                  <span className='cinema-detail-poster-fallback'>暂无封面</span>
                )}
              </div>

              <div className='cinema-detail-info'>
                <div className='short-drama-detail-source'>
                  {providerLabel}短剧
                </div>
                <h1 className='cinema-detail-title'>{detail.title}</h1>
                <div className='cinema-detail-meta'>
                  {detail.episodeCount ? (
                    <span className='is-score'>
                      <Star size={15} fill='currentColor' aria-hidden='true' />
                      {detail.episodeCount} 集
                    </span>
                  ) : null}
                  {detail.category ? <span>{detail.category}</span> : null}
                  {detail.author ? <span>{detail.author}</span> : null}
                  {detail.subtitle ? <span>{detail.subtitle}</span> : null}
                </div>

                <div className='cinema-detail-actions'>
                  <button
                    type='button'
                    className='cinema-detail-play'
                    onClick={() => openEpisode(playableEpisode)}
                  >
                    <Play size={18} fill='currentColor' aria-hidden='true' />
                    {resumeEpisode ? `继续播放 第 ${resumeEpisode.number} 集` : '立即播放'}
                  </button>
                  <button
                    type='button'
                    className='cinema-detail-fav'
                    aria-pressed={favorited}
                    disabled={favoriteBusy}
                    onClick={() => void toggleFavorite()}
                  >
                    <Star
                      size={18}
                      fill={favorited ? 'currentColor' : 'none'}
                      aria-hidden='true'
                    />
                    {favorited ? '已收藏' : '收藏'}
                  </button>
                  {detail.score ? (
                    <span className='short-drama-score'>{detail.score}</span>
                  ) : null}
                </div>

                {detail.description ? (
                  <div className='cinema-detail-summary'>
                    <p className='cinema-detail-synopsis' data-clamped={!expanded}>
                      {detail.description}
                    </p>
                    {detail.description.length > 90 ? (
                      <button
                        type='button'
                        className='cinema-detail-more'
                        onClick={() => setExpanded((value) => !value)}
                      >
                        {expanded ? '收起' : '展开'}
                      </button>
                    ) : null}
                  </div>
                ) : null}

                {detail.tags && detail.tags.length > 0 ? (
                  <div className='short-drama-tags'>
                    {detail.tags.map((tag) => (
                      <span key={tag}>{tag}</span>
                    ))}
                  </div>
                ) : null}
              </div>
            </div>

            {playNotice ? (
              <div className='cinema-detail-notice' role='status'>
                <span>{playNotice}</span>
                <button type='button' onClick={() => setPlayNotice('')}>
                  知道了
                </button>
              </div>
            ) : null}

            <section className='cinema-detail-section'>
              <div className='cinema-detail-section-head'>
                <h2 className='cinema-detail-section-title'>
                  选集
                  {episodes.length > 0 ? (
                    <span className='cinema-detail-count'>共 {episodes.length} 集</span>
                  ) : null}
                </h2>
                {ranges.length > 1 ? (
                  <div className='short-drama-ranges scrollbar-hide' role='group' aria-label='选集范围'>
                    {ranges.map((range) => (
                      <button
                        key={range.from}
                        type='button'
                        className='short-drama-range'
                        aria-pressed={activeRange.from === range.from}
                        onClick={() => setRangeStart(range.from)}
                      >
                        {range.from}-{range.to}
                      </button>
                    ))}
                  </div>
                ) : null}
              </div>

              {visibleEpisodes.length > 0 ? (
                <div className='cinema-detail-eplist short-drama-episodes'>
                  {visibleEpisodes.map((episode) => (
                    <button
                      key={episode.id}
                      type='button'
                      className='cinema-detail-eplist-item'
                      onClick={() => openEpisode(episode)}
                      aria-current={
                        resumeEpisodeNumber === episode.number ? 'true' : undefined
                      }
                      title={episode.title || `第 ${episode.number} 集`}
                    >
                      <span className='cinema-detail-eplist-num'>{episode.number}</span>
                      <span className='cinema-detail-eplist-title'>
                        {episode.title || `第 ${episode.number} 集`}
                      </span>
                    </button>
                  ))}
                </div>
              ) : (
                <p className='cinema-detail-empty'>暂无分集信息</p>
              )}
            </section>

            {detail.related.length > 0 ? (
              <section className='cinema-detail-section cinema-detail-related'>
                <div className='cinema-detail-section-head'>
                  <h2 className='cinema-detail-section-title'>相关推荐</h2>
                </div>
                <div className='cinema-detail-shelf short-drama-shelf'>
                  {detail.related.map((item) => (
                    <div key={`${item.provider}-${item.id}`} className='cinema-detail-shelf-item'>
                      <ShortDramaCard item={item} />
                    </div>
                  ))}
                </div>
              </section>
            ) : null}
          </>
        ) : null}
      </main>
    </PageLayout>
  );
}

export default function ShortDramaDetailPage() {
  return (
    <Suspense>
      <ShortDramaDetailClient />
    </Suspense>
  );
}
