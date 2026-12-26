/* eslint-disable @typescript-eslint/no-explicit-any, no-console */

'use client';

import { Loader2, Play, Star } from 'lucide-react';
import Link from 'next/link';
import { useSearchParams } from 'next/navigation';
import { Suspense, useEffect, useMemo, useState } from 'react';

import {
  deleteFavorite,
  getPlayRecord,
  isFavorited,
  saveFavorite,
} from '@/lib/db.client';
import { getFreshEpisodeDetail } from '@/lib/episode-detail.client';
import { getPlaybackSources } from '@/lib/playback-search.client';
import { sourcePreference } from '@/lib/source-performance.client';
import { appendSpecialSourceParam, isSpecialSourceContext } from '@/lib/special-source.client';
import { getTMDBImageUrl } from '@/lib/tmdb.client';
import type { DoubanItem, SearchResult } from '@/lib/types';

import PageLayout from '@/components/PageLayout';
import ProxyImage from '@/components/ProxyImage';
import VideoCard from '@/components/VideoCard';

interface CastPerson {
  name: string;
  role?: string;
  photo?: string;
}

interface DetailMeta {
  title: string;
  originalTitle?: string;
  poster?: string;
  backdrop?: string;
  year?: string;
  rating?: number;
  ratingCount?: number;
  intro?: string;
  genres?: string[];
  directors?: string[];
  actors?: CastPerson[];
  countries?: string[];
  duration?: string;
  episodesCount?: number;
  releaseDate?: string;
  type?: 'movie' | 'tv';
  sourceName?: string;
}

const normalizeText = (value: string) =>
  value.replace(/[\s·:：\-—._]/g, '').toLowerCase();

const pickBestSearchResult = (
  results: SearchResult[],
  title: string,
  year?: string
) => {
  if (!results.length) return undefined;
  const target = normalizeText(title);
  let candidates = results.filter((item) => normalizeText(item.title) === target);
  if (!candidates.length) {
    candidates = results.filter(
      (item) =>
        normalizeText(item.title).includes(target) ||
        target.includes(normalizeText(item.title))
    );
  }
  if (!candidates.length) candidates = results;
  const ranked = [...candidates].sort((a, b) => {
    const yearA = year && a.year === year ? 1 : 0;
    const yearB = year && b.year === year ? 1 : 0;
    if (yearA !== yearB) return yearB - yearA;
    const weightDiff = (b.weight || 0) - (a.weight || 0);
    if (weightDiff !== 0) return weightDiff;
    return (b.episodes?.length || 0) - (a.episodes?.length || 0);
  });
  const first = ranked[0];
  if (!year || first.year !== year || normalizeText(first.title) !== target) return first;
  // 仅在同名同年且覆盖原候选所有可播集数时参考历史表现。
  const preference = sourcePreference();
  return ranked.reduce((best, item) => {
    if (item.year !== year || !item.episodes?.length || preference(item) <= preference(best)) {
      return best;
    }
    const missing = first.episodes?.some((url, index) => url && !item.episodes[index]);
    return missing ? best : item;
  }, first);
};

const mapDoubanDetail = (data: any, fallback: DetailMeta): DetailMeta => {
  const poster =
    data.cover_url || data.pic?.large || data.pic?.normal || fallback.poster;
  return {
    title: data.title || fallback.title,
    originalTitle:
      data.original_title && data.original_title !== data.title
        ? data.original_title
        : undefined,
    poster,
    year: data.year || fallback.year,
    rating:
      typeof data.rating?.value === 'number' && data.rating.value > 0
        ? data.rating.value
        : fallback.rating,
    ratingCount: data.rating?.count,
    intro: data.intro || fallback.intro,
    genres: Array.isArray(data.genres) ? data.genres : fallback.genres,
    directors: Array.isArray(data.directors)
      ? data.directors.map((person: any) => person?.name).filter(Boolean)
      : undefined,
    actors: Array.isArray(data.actors)
      ? data.actors
          .map((person: any) => ({
            name: person?.name,
            role: person?.character || undefined,
          }))
          .filter((person: CastPerson) => person.name)
      : undefined,
    countries: Array.isArray(data.countries) ? data.countries : undefined,
    duration: Array.isArray(data.durations) ? data.durations[0] : undefined,
    episodesCount: data.episodes_count,
    releaseDate: Array.isArray(data.pubdate)
      ? data.pubdate[0]?.split('(')[0]
      : undefined,
    type: data.type === 'movie' ? 'movie' : 'tv',
  };
};

const mapTmdbDetail = (
  data: any,
  fallback: DetailMeta,
  type: 'movie' | 'tv'
): DetailMeta => {
  const title = data.title || data.name || fallback.title;
  const originalTitle = data.original_title || data.original_name;
  const date = data.release_date || data.first_air_date || '';
  const runtime =
    data.runtime ||
    (Array.isArray(data.episode_run_time) ? data.episode_run_time[0] : undefined);
  return {
    title,
    originalTitle:
      originalTitle && originalTitle !== title ? originalTitle : undefined,
    poster: data.poster_path
      ? getTMDBImageUrl(data.poster_path, 'w500')
      : fallback.poster,
    backdrop: data.backdrop_path
      ? getTMDBImageUrl(data.backdrop_path, 'w1280')
      : undefined,
    year: date ? String(date).slice(0, 4) : fallback.year,
    rating: data.vote_average > 0 ? data.vote_average : fallback.rating,
    ratingCount: data.vote_count,
    intro: data.overview || fallback.intro,
    genres: Array.isArray(data.genres)
      ? data.genres.map((genre: any) => genre?.name).filter(Boolean)
      : undefined,
    directors: Array.isArray(data.credits?.crew)
      ? data.credits.crew
          .filter((person: any) => person?.job === 'Director')
          .map((person: any) => person?.name)
      : undefined,
    actors: Array.isArray(data.credits?.cast)
      ? data.credits.cast.slice(0, 14).map((person: any) => ({
          name: person?.name,
          role: person?.character || undefined,
          photo: person?.profile_path
            ? getTMDBImageUrl(person.profile_path, 'w185')
            : undefined,
        }))
      : undefined,
    countries: Array.isArray(data.production_countries)
      ? data.production_countries.map((country: any) => country?.name).filter(Boolean)
      : undefined,
    duration: runtime ? `${runtime} 分钟` : undefined,
    episodesCount: data.number_of_episodes,
    releaseDate: date || undefined,
    type,
  };
};

const mapSourceDetail = (data: any, fallback: DetailMeta): DetailMeta => {
  const typeName = typeof data.type_name === 'string' ? data.type_name : '';
  const episodeCount = Array.isArray(data.episodes) ? data.episodes.length : 0;
  return {
    title: data.title || fallback.title,
    poster: data.poster || fallback.poster,
    year: data.year || fallback.year,
    intro: data.desc || fallback.intro,
    genres: typeName ? typeName.split(/[\s/、,，]+/).filter(Boolean) : fallback.genres,
    episodesCount: episodeCount || fallback.episodesCount,
    type:
      /电影/.test(typeName) || fallback.type === 'movie'
        ? 'movie'
        : /剧|综艺|动漫|纪录|短剧/.test(typeName) || episodeCount > 1
          ? 'tv'
          : fallback.type,
    sourceName: data.source_name || fallback.sourceName,
  };
};

function DetailPageClient() {
  const searchParams = useSearchParams();

  const queryDoubanId = searchParams.get('douban_id') || '';
  const queryTmdbId = searchParams.get('tmdb_id') || '';
  const querySource = searchParams.get('source') || '';
  const queryVodId = searchParams.get('id') || '';
  const queryTitle = (searchParams.get('title') || '').trim();
  const queryPoster = searchParams.get('poster') || '';
  const queryYear = searchParams.get('year') || '';
  const rawType = searchParams.get('type') || searchParams.get('stype') || '';
  const queryType: 'movie' | 'tv' | '' =
    rawType === 'movie' || rawType === 'tv' ? rawType : '';
  const querySearchTitle = (searchParams.get('stitle') || '').trim();
  const queryPrefer = searchParams.get('prefer') === 'true';
  const queryIsDuanju = searchParams.get('is_duanju') === '1';
  const querySourceName = searchParams.get('source_name') || '';

  const initialMeta = useMemo<DetailMeta>(
    () => ({
      title: queryTitle || '影片详情',
      poster: queryPoster || undefined,
      year: queryYear || undefined,
      type: queryType || undefined,
    }),
    [queryTitle, queryPoster, queryYear, queryType]
  );

  const [meta, setMeta] = useState<DetailMeta>(initialMeta);
  const [metaError, setMetaError] = useState('');
  const [episodes, setEpisodes] = useState<string[]>([]);
  const [episodeTitles, setEpisodeTitles] = useState<string[]>([]);
  const [episodesLoading, setEpisodesLoading] = useState(true);
  const [episodesSource, setEpisodesSource] = useState('');
  const [playSource, setPlaySource] = useState<{
    source: string;
    id: string;
    title?: string;
    year?: string;
    searchQuery?: string;
  } | null>(null);
  const [related, setRelated] = useState<DoubanItem[]>([]);
  const [favorited, setFavorited] = useState(false);
  const [favoriteBusy, setFavoriteBusy] = useState(false);
  const [expanded, setExpanded] = useState(false);
  const [resumeIndex, setResumeIndex] = useState<number | null>(null);
  const [reloadKey, setReloadKey] = useState(0);

  useEffect(() => {
    let cancelled = false;
    const hasDirectSource = Boolean(querySource && queryVodId);
    const controller = new AbortController();
    const { signal } = controller;
    const special = isSpecialSourceContext();

    setMeta(initialMeta);
    setMetaError('');
    setEpisodes([]);
    setEpisodeTitles([]);
    setEpisodesLoading(true);
    setEpisodesSource('');
    setPlaySource(null);
    setRelated([]);
    setResumeIndex(null);
    setExpanded(false);

    const displayEpisodes = (source: SearchResult, searchQuery?: string) => {
      if (cancelled) return;
      setPlaySource({
        source: source.source, id: source.id, title: source.title,
        year: source.year, searchQuery,
      });
      setEpisodes(Array.isArray(source.episodes) ? source.episodes : []);
      setEpisodeTitles(Array.isArray(source.episodes_titles) ? source.episodes_titles : []);
      setEpisodesSource(source.source_name || querySourceName);
      setEpisodesLoading(false);
    };

    const load = async () => {
      let resolved = initialMeta;
      // 片名已知时先发起搜索，详情和搜索并行。共享请求由播放页接续使用。
      const term = querySearchTitle || queryTitle;
      let metadataReady = !queryDoubanId && !queryTmdbId;
      let earlyResults: SearchResult[] = [];
      let preview: SearchResult | undefined;
      const showFirstMatch = (results: SearchResult[], searchQuery: string) => {
        if (cancelled || preview) return;
        if (!metadataReady) {
          earlyResults = results;
          return;
        }
        const title = normalizeText(resolved.title);
        const year = resolved.year || queryYear;
        if (!title || !year) return;
        preview = results.find(item =>
          normalizeText(item.title) === title && item.year === year && item.episodes?.some(Boolean)
        );
        if (preview) displayEpisodes(preview, searchQuery);
      };
      const search = (title: string) => getPlaybackSources(title, special, {
        onProgress: results => showFirstMatch(results, title),
      }).catch(() => []);
      const pendingSearch = !hasDirectSource && term ? search(term) : null;
      const direct = hasDirectSource
        ? getFreshEpisodeDetail(querySource, queryVodId, special)
          .then(data => {
            displayEpisodes(data);
            return data;
          }).catch(() => {
            if (!cancelled) {
              setPlaySource({ source: querySource, id: queryVodId, title: queryTitle, year: queryYear });
              setEpisodesSource(querySourceName);
              setEpisodesLoading(false);
            }
            return null;
          })
        : null;

      try {
        if (queryDoubanId) {
          const response = await fetch(
            `/api/douban/detail?id=${encodeURIComponent(queryDoubanId)}`, { signal }
          );
          if (!response.ok) throw new Error('获取豆瓣详情失败');
          resolved = mapDoubanDetail(await response.json(), initialMeta);
        } else if (queryTmdbId) {
          const tmdbType = queryType === 'tv' ? 'tv' : 'movie';
          const response = await fetch(
            `/api/tmdb/detail?id=${encodeURIComponent(queryTmdbId)}&type=${tmdbType}`, { signal }
          );
          if (!response.ok) throw new Error('获取 TMDB 详情失败');
          resolved = mapTmdbDetail(await response.json(), initialMeta, tmdbType);
        } else if (direct) {
          const data = await direct;
          if (!data) throw new Error('获取片源详情失败');
          resolved = mapSourceDetail(data, initialMeta);
        }
      } catch (error) {
        if (!cancelled) setMetaError(error instanceof Error ? error.message : '获取详情失败');
      }

      if (cancelled) return;
      setMeta(resolved);
      metadataReady = true;

      if (!hasDirectSource) {
        if (earlyResults.length) showFirstMatch(earlyResults, term);
        const title = resolved.title || queryTitle;
        let searchQuery = term || title;
        let results = await (pendingSearch ?? search(searchQuery));
        if (cancelled) return;
        // 上游返回的正式片名不同时，已有结果能准确匹配就不再搜索。
        if (!querySearchTitle && title && normalizeText(title) !== normalizeText(searchQuery) &&
          !results.some(item => normalizeText(item.title) === normalizeText(title))) {
          searchQuery = title;
          results = await search(title);
          if (cancelled) return;
        }
        const picked = pickBestSearchResult(results, title || searchQuery, resolved.year || queryYear);
        if (picked && picked !== preview) displayEpisodes(picked, searchQuery);
        else if (!preview) setEpisodesLoading(false);
      }

      if (queryDoubanId) {
        const relatedKind = resolved.type === 'movie' ? 'movie' : 'tv';
        try {
          const response = await fetch(
            `/api/douban/recommends?kind=${relatedKind}&limit=12`, { signal }
          );
          if (response.ok) {
            const data = await response.json();
            if (!cancelled && data.code === 200 && Array.isArray(data.list)) {
              setRelated(
                data.list
                  .filter((item: DoubanItem) => item.id !== queryDoubanId)
                  .slice(0, 12)
              );
            }
          }
        } catch {
          // 相关推荐失败不影响详情页
        }
      }
    };

    void load();
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [
    queryDoubanId,
    queryTmdbId,
    querySource,
    queryVodId,
    queryTitle,
    queryYear,
    queryType,
    querySearchTitle,
    querySourceName,
    initialMeta,
    reloadKey,
  ]);

  const favoriteSource = querySource || (queryDoubanId ? 'douban' : queryTmdbId ? 'tmdb' : '');
  const favoriteId = querySource ? queryVodId : queryDoubanId || queryTmdbId;

  useEffect(() => {
    let cancelled = false;
    if (!favoriteSource || !favoriteId) {
      setFavorited(false);
      return;
    }
    isFavorited(favoriteSource, favoriteId)
      .then((value) => {
        if (!cancelled) setFavorited(value);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [favoriteSource, favoriteId]);

  useEffect(() => {
    let cancelled = false;
    if (!playSource?.source || !playSource?.id) {
      setResumeIndex(null);
      return;
    }
    getPlayRecord(playSource.source, playSource.id)
      .then((record) => {
        if (cancelled) return;
        setResumeIndex(record?.index || null);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [playSource?.source, playSource?.id]);

  const toggleFavorite = async () => {
    if (!favoriteSource || !favoriteId || favoriteBusy) return;
    setFavoriteBusy(true);
    try {
      if (favorited) {
        await deleteFavorite(favoriteSource, favoriteId);
        setFavorited(false);
      } else {
        await saveFavorite(favoriteSource, favoriteId, {
          title: meta.title,
          source_name:
            episodesSource ||
            querySourceName ||
            (favoriteSource === 'douban'
              ? '豆瓣'
              : favoriteSource === 'tmdb'
                ? 'TMDB'
                : ''),
          year: meta.year || queryYear || '',
          cover: meta.poster || queryPoster || '',
          total_episodes: episodes.length || meta.episodesCount || 1,
          save_time: Date.now(),
        });
        setFavorited(true);
      }
    } catch (error) {
      console.error('切换收藏状态失败:', error);
    } finally {
      setFavoriteBusy(false);
    }
  };

  const buildPlayHref = (episodeIndex?: number) => {
    const params = new URLSearchParams();
    if (playSource?.source && playSource?.id) {
      params.set('source', playSource.source);
      params.set('id', playSource.id);
      params.set('title', playSource.title || meta.title);
      const year = playSource.year || meta.year || queryYear;
      if (year) params.set('year', year);
    } else if (querySource && queryVodId) {
      params.set('source', querySource);
      params.set('id', queryVodId);
      params.set('title', meta.title);
      const year = meta.year || queryYear;
      if (year) params.set('year', year);
    } else {
      params.set('title', meta.title || queryTitle);
      const year = meta.year || queryYear;
      if (year) params.set('year', year);
      const stype = queryType || meta.type;
      if (stype) params.set('stype', stype);
      if (queryPrefer) params.set('prefer', 'true');
    }
    if (episodeIndex !== undefined) {
      // 竖屏短剧播放器接收数组下标，普通播放器接收从 1 开始的集数。
      params.set('episode', String(queryIsDuanju ? episodeIndex : episodeIndex + 1));
    }
    const searchQuery = playSource?.searchQuery || querySearchTitle;
    if (searchQuery) params.set('stitle', searchQuery);
    const path = queryIsDuanju ? '/duanju/play' : '/play';
    return appendSpecialSourceParam(`${path}?${params.toString()}`);
  };

  const metaParts = useMemo(() => {
    const parts: string[] = [];
    if (meta.year) parts.push(meta.year);
    if (meta.countries?.length) parts.push(meta.countries.slice(0, 1).join(''));
    if (meta.genres?.length) parts.push(meta.genres.slice(0, 3).join(' / '));
    if (meta.type === 'movie' && meta.duration) parts.push(meta.duration);
    if (meta.type !== 'movie' && meta.episodesCount) {
      parts.push(`共 ${meta.episodesCount} 集`);
    }
    if (!parts.length && meta.releaseDate) parts.push(meta.releaseDate);
    return parts;
  }, [meta]);

  const hasTitledEpisodes =
    episodeTitles.length === episodes.length &&
    episodeTitles.some(
      (title) => title && title.trim() && !/^第\s*\d+\s*[集期话]?$/.test(title.trim())
    );

  const castPeople: CastPerson[] = meta.actors?.length
    ? meta.actors
    : (meta.directors || []).map((name) => ({ name }));

  const playLabel =
    resumeIndex && meta.type !== 'movie' && episodes.length > 1
      ? resumeIndex > 1
        ? `继续播放 第 ${resumeIndex} 集`
        : '继续播放'
      : '立即播放';

  return (
    <PageLayout activePath='/detail'>
      <main className='cinema-detail'>
        {meta.backdrop || meta.poster ? (
          <div className='cinema-detail-backdrop' aria-hidden='true'>
            {meta.backdrop ? (
              <ProxyImage
                originalSrc={meta.backdrop}
                alt=''
                loading='eager'
                referrerPolicy='no-referrer'
                className='cinema-detail-bg'
              />
            ) : meta.poster ? (
              <ProxyImage
                originalSrc={meta.poster}
                alt=''
                loading='eager'
                referrerPolicy='no-referrer'
                className='cinema-detail-bg cinema-detail-bg-ambient'
              />
            ) : null}
            <div className='cinema-detail-shade' />
          </div>
        ) : (
          <div className='cinema-detail-backdrop cinema-detail-backdrop-fallback' aria-hidden='true'>
            <div className='cinema-detail-shade' />
          </div>
        )}

        <div className='cinema-detail-head'>
          <div className='cinema-detail-poster'>
            {meta.poster ? (
              <ProxyImage
                originalSrc={meta.poster}
                alt={meta.title}
                loading='eager'
                referrerPolicy='no-referrer'
                className='cinema-detail-poster-img'
              />
            ) : (
              <span className='cinema-detail-poster-fallback'>暂无封面</span>
            )}
          </div>

          <div className='cinema-detail-info'>
            <h1 className='cinema-detail-title'>{meta.title}</h1>
            {meta.originalTitle && (
              <div className='cinema-detail-orig'>{meta.originalTitle}</div>
            )}

            {(meta.rating || metaParts.length > 0) && (
              <div className='cinema-detail-meta'>
                {meta.rating ? (
                  <span className='is-score'>
                    <Star size={15} fill='currentColor' aria-hidden='true' />
                    {meta.rating.toFixed(1)}
                  </span>
                ) : null}
                {metaParts.map((part) => (
                  <span key={part}>{part}</span>
                ))}
              </div>
            )}

            <div className='cinema-detail-actions'>
              <Link
                href={buildPlayHref()}
                prefetch={false}
                className='cinema-detail-play'
              >
                <Play size={18} fill='currentColor' aria-hidden='true' />
                {playLabel}
              </Link>
              {favoriteSource && favoriteId && (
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
              )}
            </div>

            {meta.intro && (
              <div className='cinema-detail-summary'>
                <p
                  className='cinema-detail-synopsis'
                  data-clamped={!expanded}
                >
                  {meta.intro}
                </p>
                {meta.intro.length > 90 && (
                  <button
                    type='button'
                    className='cinema-detail-more'
                    onClick={() => setExpanded((value) => !value)}
                  >
                    {expanded ? '收起' : '展开'}
                  </button>
                )}
              </div>
            )}

            {(meta.directors?.length || meta.actors?.length) && (
              <dl className='cinema-detail-credits'>
                {meta.directors?.length ? (
                  <div>
                    <dt>导演</dt>
                    <dd>{meta.directors.join(' / ')}</dd>
                  </div>
                ) : null}
                {meta.actors?.length ? (
                  <div>
                    <dt>主演</dt>
                    <dd>
                      {meta.actors.slice(0, 6).map((person) => person.name).join(' / ')}
                    </dd>
                  </div>
                ) : null}
              </dl>
            )}
          </div>
        </div>

        {metaError && (
          <div className='cinema-detail-notice' role='status'>
            <span>{metaError}，已显示基础信息</span>
            <button type='button' onClick={() => setReloadKey((key) => key + 1)}>
              重试
            </button>
          </div>
        )}

        {meta.type !== 'movie' && (
          <section className='cinema-detail-section'>
            <div className='cinema-detail-section-head'>
              <h2 className='cinema-detail-section-title'>
                选集
                {episodes.length > 0 && (
                  <span className='cinema-detail-count'>
                    共 {episodes.length} 集
                    {episodesSource ? ` · ${episodesSource}` : ''}
                  </span>
                )}
              </h2>
            </div>
            {episodesLoading ? (
              <div className='cinema-detail-episodes-loading' role='status'>
                <Loader2 size={18} className='animate-spin' aria-hidden='true' />
                正在匹配播放源…
              </div>
            ) : episodes.length > 0 ? (
              hasTitledEpisodes ? (
                <div className='cinema-detail-eplist'>
                  {episodes.map((_, index) => (
                    <Link
                      key={index}
                      href={buildPlayHref(index)}
                      prefetch={false}
                      className='cinema-detail-eplist-item'
                    >
                      <span className='cinema-detail-eplist-num'>
                        第 {index + 1} 集
                      </span>
                      <span className='cinema-detail-eplist-title'>
                        {episodeTitles[index]}
                      </span>
                    </Link>
                  ))}
                </div>
              ) : (
                <div className='cinema-detail-eps'>
                  {episodes.map((_, index) => (
                    <Link
                      key={index}
                      href={buildPlayHref(index)}
                      prefetch={false}
                      className='cinema-detail-ep'
                    >
                      {index + 1}
                    </Link>
                  ))}
                </div>
              )
            ) : (
              <p className='cinema-detail-empty'>
                暂未匹配到播放源，可点击上方播放按钮自动搜索
              </p>
            )}
          </section>
        )}

        {castPeople.length > 0 && (
          <section className='cinema-detail-section'>
            <div className='cinema-detail-section-head'>
              <h2 className='cinema-detail-section-title'>演职员</h2>
            </div>
            <ul className='cinema-detail-cast'>
              {castPeople.slice(0, 16).map((person, index) => (
                <li key={`${person.name}-${index}`} className='cinema-detail-cast-item'>
                  <span className='cinema-detail-avatar'>
                    {person.photo ? (
                      <ProxyImage
                        originalSrc={person.photo}
                        alt={person.name}
                        referrerPolicy='no-referrer'
                        className='cinema-detail-avatar-img'
                      />
                    ) : (
                      Array.from(person.name)[0] || '?'
                    )}
                  </span>
                  <span className='cinema-detail-cast-name' title={person.name}>
                    {person.name}
                  </span>
                  {person.role && (
                    <span className='cinema-detail-cast-role' title={person.role}>
                      {person.role}
                    </span>
                  )}
                </li>
              ))}
            </ul>
          </section>
        )}

        {related.length > 0 && (
          <section className='cinema-detail-section cinema-detail-related'>
            <div className='cinema-detail-section-head'>
              <h2 className='cinema-detail-section-title'>相关推荐</h2>
            </div>
            <div className='cinema-detail-shelf'>
              {related.map((item) => (
                <div key={item.id} className='cinema-detail-shelf-item'>
                  <VideoCard
                    from='douban'
                    id={item.id}
                    douban_id={Number(item.id)}
                    poster={item.poster}
                    title={item.title}
                    year={item.year}
                    rate={item.rate}
                    type={meta.type === 'movie' ? 'movie' : 'tv'}
                  />
                </div>
              ))}
            </div>
          </section>
        )}
      </main>
    </PageLayout>
  );
}

export default function DetailPage() {
  return (
    <Suspense>
      <DetailPageClient />
    </Suspense>
  );
}
