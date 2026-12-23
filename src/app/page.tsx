/* eslint-disable @typescript-eslint/no-explicit-any, react-hooks/exhaustive-deps, no-console */

'use client';

import { ChevronRight } from 'lucide-react';
import Link from 'next/link';
import { Suspense, useEffect, useState } from 'react';

import { getDoubanCategories } from '@/lib/douban.client';
import { getGenreNames, getTMDBImageUrl, TMDBItem } from '@/lib/tmdb.client';
import type { ShortDramaItem } from '@/lib/short-drama/types';
import { DoubanItem } from '@/lib/types';

import CinemaHero, { CinemaFeature } from '@/components/CinemaHero';
import FireworksCanvas from '@/components/FireworksCanvas';
import HttpWarningDialog from '@/components/HttpWarningDialog';
import PageLayout from '@/components/PageLayout';
import ShortDramaCard from '@/components/ShortDramaCard';
import { useSite } from '@/components/SiteProvider';
import VideoCard from '@/components/VideoCard';

// 首页模块配置接口
interface HomeModule {
  id: string;
  name: string;
  enabled: boolean;
  order: number;
}

type HotCategoryId = 'tv' | 'movie' | 'variety' | 'anime' | 'documentary' | 'duanju';

interface HotCategoryDef {
  id: HotCategoryId;
  moduleId: string;
  label: string;
  href: string;
}

const HOT_CATEGORIES: HotCategoryDef[] = [
  { id: 'tv', moduleId: 'hotTvShows', label: '电视剧', href: '/douban?type=tv' },
  { id: 'movie', moduleId: 'hotMovies', label: '电影', href: '/douban?type=movie' },
  { id: 'variety', moduleId: 'hotVarietyShows', label: '综艺', href: '/douban?type=show' },
  { id: 'anime', moduleId: 'hotAnime', label: '动漫', href: '/douban?type=anime' },
  { id: 'documentary', moduleId: 'hotDocumentary', label: '纪录片', href: '/douban?type=tv&category=tv_documentary' },
  { id: 'duanju', moduleId: 'hotDuanju', label: '短剧', href: '/short-drama' },
];

const DEFAULT_HOME_MODULES: HomeModule[] = HOT_CATEGORIES.map((category, index) => ({
  id: category.moduleId,
  name: `${category.label}热播`,
  enabled: true,
  order: index,
}));

type HotWallItem =
  | { key: string; category: Exclude<HotCategoryId, 'duanju'>; data: DoubanItem }
  | { key: string; category: 'duanju'; data: ShortDramaItem };

const normalizeHomeModules = (raw: unknown): HomeModule[] => {
  if (!Array.isArray(raw)) return DEFAULT_HOME_MODULES;
  const hasFullSet = DEFAULT_HOME_MODULES.every((def) =>
    raw.some((item: any) => item && item.id === def.id)
  );
  if (!hasFullSet) {
    const savedById = new Map(
      raw
        .filter((item: any) => item && typeof item === 'object' && typeof item.id === 'string')
        .map((item: any) => [item.id, item])
    );
    return DEFAULT_HOME_MODULES.map((def) => {
      const saved = savedById.get(def.id) as { enabled?: boolean } | undefined;
      return saved ? { ...def, enabled: saved.enabled !== false } : def;
    });
  }
  const known = new Map(DEFAULT_HOME_MODULES.map((module) => [module.id, module]));
  const normalized: HomeModule[] = [];
  raw.forEach((item: any) => {
    if (!item || typeof item !== 'object') return;
    const def = known.get(item.id);
    if (!def || normalized.some((entry) => entry.id === def.id)) return;
    normalized.push({
      ...def,
      enabled: item.enabled !== false,
      order: typeof item.order === 'number' ? item.order : def.order,
    });
  });
  DEFAULT_HOME_MODULES.forEach((def) => {
    if (!normalized.some((entry) => entry.id === def.id)) normalized.push(def);
  });
  return normalized
    .sort((a, b) => a.order - b.order)
    .map((module, index) => ({ ...module, order: index }));
};

function HomeClient() {
  // 移除了 activeTab 状态，收藏夹功能已移到 UserMenu
  const [hotMovies, setHotMovies] = useState<DoubanItem[]>([]);
  const [hotTvShows, setHotTvShows] = useState<DoubanItem[]>([]);
  const [hotVarietyShows, setHotVarietyShows] = useState<DoubanItem[]>([]);
  const [hotAnime, setHotAnime] = useState<DoubanItem[]>([]);
  const [hotDocumentary, setHotDocumentary] = useState<DoubanItem[]>([]);
  const [hotDuanju, setHotDuanju] = useState<ShortDramaItem[]>([]);
  const [loading, setLoading] = useState(true);
  const { announcement, announcementDisplayMode, siteName } = useSite();
  const [features, setFeatures] = useState<CinemaFeature[]>([]);
  const [selection, setSelection] = useState<CinemaFeature>();
  const [slide, setSlide] = useState(0);
  const [paused, setPaused] = useState(true);
  const [heroHovered, setHeroHovered] = useState(false);
  const [activeCategory, setActiveCategory] = useState<'all' | HotCategoryId>('all');

  useEffect(() => {
    setPaused(window.matchMedia('(prefers-reduced-motion: reduce)').matches);
  }, []);

  useEffect(() => {
    if (paused || heroHovered || selection || features.length < 2) return;
    const timer = window.setInterval(() => {
      if (!document.hidden && !document.activeElement?.closest('.cinema-home-feature')) {
        setSlide((index) => (index + 1) % features.length);
      }
    }, 8000);
    return () => window.clearInterval(timer);
  }, [features.length, heroHovered, paused, selection]);

  // 首页模块配置状态
  const [homeModules, setHomeModules] = useState<HomeModule[]>(DEFAULT_HOME_MODULES);

  const [showAnnouncement, setShowAnnouncement] = useState(false);
  const [showHttpWarning, setShowHttpWarning] = useState(true);

  useEffect(() => {
    const controller = new AbortController();
    fetch('/api/tmdb/trending', { signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) return;
        const result = await response.json();
        if (result.code !== 200 || !Array.isArray(result.list) || controller.signal.aborted) return;
        const items: (TMDBItem & { genres?: string[] })[] = result.list;
        setFeatures(items.filter((item) => item.title && item.backdrop_path).map((feature) => ({
          title: feature.title,
          tmdbId: feature.id,
          type: feature.media_type,
          backdrop: getTMDBImageUrl(feature.backdrop_path ?? null, 'w1280'),
          poster: getTMDBImageUrl(feature.poster_path),
          genres: feature.genres?.slice(0, 3) || getGenreNames(feature.genre_ids, 3),
          year: feature.release_date?.match(/^[0-9]{4}/)?.[0],
          rate:
            feature.vote_average > 0
              ? feature.vote_average.toFixed(1)
              : undefined,
          description: feature.overview,
        })));
      })
      .catch(() => {
        // The stage can still use the regular home recommendations.
      });
    return () => controller.abort();
  }, []);

  const loadHomeLayoutSettings = () => {
    if (typeof window === 'undefined') return;

    const savedHomeModules = localStorage.getItem('homeModules');
    if (savedHomeModules) {
      try {
        setHomeModules(normalizeHomeModules(JSON.parse(savedHomeModules)));
      } catch (error) {
        console.error('解析首页模块配置失败:', error);
      }
    }

  };

  // 加载首页模块配置
  useEffect(() => {
    loadHomeLayoutSettings();
  }, []);

  // 监听首页模块配置更新事件
  useEffect(() => {
    const handleHomeModulesUpdated = () => {
      loadHomeLayoutSettings();
    };

    window.addEventListener('homeModulesUpdated', handleHomeModulesUpdated);
    return () => {
      window.removeEventListener(
        'homeModulesUpdated',
        handleHomeModulesUpdated
      );
    };
  }, []);

  // 检查公告弹窗状态
  useEffect(() => {
    if (typeof window !== 'undefined' && announcement) {
      // 会话级标记：只在首次访问站点时弹出，导航切回首页不重复弹
      if (sessionStorage.getItem('announcementShown')) {
        return;
      }
      // 每次显示模式：每次新会话首次访问弹出一次
      if (announcementDisplayMode === 'every') {
        setShowAnnouncement(true);
        sessionStorage.setItem('announcementShown', '1');
        return;
      }
      // 单次显示模式：localStorage 记住已看过的公告文本，换公告则重新弹出
      const hasSeenAnnouncement = localStorage.getItem('hasSeenAnnouncement');
      if (hasSeenAnnouncement !== announcement) {
        setShowAnnouncement(true);
      } else {
        setShowAnnouncement(Boolean(!hasSeenAnnouncement && announcement));
      }
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [announcement, announcementDisplayMode]);

  useEffect(() => {
    const CACHE_DURATION = 60 * 60 * 1000; // 1小时

    const getCache = (key: string) => {
      try {
        const cached = localStorage.getItem(key);
        if (!cached) return null;
        const { data, timestamp } = JSON.parse(cached);
        return { data, expired: Date.now() - timestamp > CACHE_DURATION };
      } catch {
        return null;
      }
    };

    const setCache = (key: string, data: any) => {
      try {
        localStorage.setItem(
          key,
          JSON.stringify({ data, timestamp: Date.now() })
        );
      } catch {
        // Ignore localStorage errors
      }
    };

    const moviesCache = getCache('homepage_movies');
    const tvShowsCache = getCache('homepage_tvshows');
    const varietyCache = getCache('homepage_variety');
    const animeCache = getCache('homepage_anime');
    const documentaryCache = getCache('homepage_documentary');
    const duanjuCache = getCache('homepage_short_drama_v2');

    if (moviesCache?.data) setHotMovies(moviesCache.data);
    if (tvShowsCache?.data) setHotTvShows(tvShowsCache.data);
    if (varietyCache?.data) setHotVarietyShows(varietyCache.data);
    if (animeCache?.data) setHotAnime(animeCache.data);
    if (documentaryCache?.data) setHotDocumentary(documentaryCache.data);
    if (duanjuCache?.data) setHotDuanju(duanjuCache.data);

    const hasCache =
      moviesCache ||
      tvShowsCache ||
      varietyCache ||
      animeCache ||
      documentaryCache ||
      duanjuCache;
    if (hasCache) setLoading(false);

    const needsRefresh =
      !moviesCache ||
      moviesCache.expired ||
      !tvShowsCache ||
      tvShowsCache.expired ||
      !varietyCache ||
      varietyCache.expired ||
      !animeCache ||
      animeCache.expired ||
      !documentaryCache ||
      documentaryCache.expired ||
      !duanjuCache ||
      duanjuCache.expired;

    if (needsRefresh) {
      (async () => {
        try {
          const [
            moviesData,
            tvShowsData,
            varietyShowsData,
            animeData,
            documentaryData,
            shortDramaResult,
          ] = await Promise.all([
            getDoubanCategories({
              kind: 'movie',
              category: '热门',
              type: '全部',
              pageLimit: 12,
            }).catch((error) => {
              console.error('获取热门电影数据失败:', error);
              return null;
            }),
            getDoubanCategories({
              kind: 'tv',
              category: 'tv',
              type: 'tv',
              pageLimit: 12,
            }).catch((error) => {
              console.error('获取热门剧集数据失败:', error);
              return null;
            }),
            getDoubanCategories({
              kind: 'tv',
              category: 'show',
              type: 'show',
              pageLimit: 12,
            }).catch((error) => {
              console.error('获取热门综艺数据失败:', error);
              return null;
            }),
            getDoubanCategories({
              kind: 'tv',
              category: 'tv',
              type: 'tv_animation',
              pageLimit: 12,
            }).catch((error) => {
              console.error('获取热播动漫数据失败:', error);
              return null;
            }),
            getDoubanCategories({
              kind: 'tv',
              category: 'tv',
              type: 'tv_documentary',
              pageLimit: 12,
            }).catch((error) => {
              console.error('获取热播纪录片数据失败:', error);
              return null;
            }),
            fetch('/api/short-drama?action=feed&provider=dongpian&sort=hot')
              .then((response) => (response.ok ? response.json() : null))
              .catch((error) => {
                console.error('获取热播短剧数据失败:', error);
                return null;
            }),
          ]);

          if (moviesData?.code === 200) {
            setHotMovies(moviesData.list);
            if (moviesData.list && moviesData.list.length > 0) {
              setCache('homepage_movies', moviesData.list);
            }
          }
          if (tvShowsData?.code === 200) {
            setHotTvShows(tvShowsData.list);
            if (tvShowsData.list && tvShowsData.list.length > 0) {
              setCache('homepage_tvshows', tvShowsData.list);
            }
          }
          if (varietyShowsData?.code === 200) {
            setHotVarietyShows(varietyShowsData.list);
            if (varietyShowsData.list && varietyShowsData.list.length > 0) {
              setCache('homepage_variety', varietyShowsData.list);
            }
          }
          if (animeData?.code === 200) {
            setHotAnime(animeData.list);
            if (animeData.list && animeData.list.length > 0) {
              setCache('homepage_anime', animeData.list);
            }
          }
          if (documentaryData?.code === 200) {
            setHotDocumentary(documentaryData.list);
            if (documentaryData.list && documentaryData.list.length > 0) {
              setCache('homepage_documentary', documentaryData.list);
            }
          }
          if (
            shortDramaResult?.code === 200 &&
            Array.isArray(shortDramaResult.data?.items) &&
            shortDramaResult.data.items.length > 0
          ) {
            const list = shortDramaResult.data.items.slice(0, 12) as ShortDramaItem[];
            setHotDuanju(list);
            setCache('homepage_short_drama_v2', list);
          }
        } catch (error) {
          console.error('获取推荐数据失败:', error);
        } finally {
          setLoading(false);
        }
      })();
    }
  }, []);

  const handleCloseAnnouncement = (announcement: string) => {
    setShowAnnouncement(false);
    localStorage.setItem('hasSeenAnnouncement', announcement); // 记录已查看弹窗
  };

  const preview = (item: DoubanItem, type: 'movie' | 'tv') => {
    const select = () => {
      const match = features.find((feature) =>
        feature.title === item.title && feature.type === type &&
        (!item.year || !feature.year || item.year === feature.year)
      );
      setSelection({ ...item, ...match, poster: item.poster, type });
    };
    return {
      onMouseEnter: () => {
        if (window.matchMedia('(hover: hover)').matches) select();
      },
      onFocus: select,
    };
  };

  const categoryItems: Record<HotCategoryId, any[]> = {
    tv: hotTvShows,
    movie: hotMovies,
    variety: hotVarietyShows,
    anime: hotAnime,
    documentary: hotDocumentary,
    duanju: hotDuanju,
  };

  const enabledCategories = homeModules
    .filter((module) => module.enabled)
    .map((module) => HOT_CATEGORIES.find((category) => category.moduleId === module.id))
    .filter((category): category is HotCategoryDef => Boolean(category));

  const availableCategories = enabledCategories.filter(
    ({ id }) => loading || categoryItems[id].length > 0
  );

  const effectiveCategory: 'all' | HotCategoryId =
    activeCategory !== 'all' && availableCategories.some(({ id }) => id === activeCategory)
      ? activeCategory
      : 'all';

  const wallItems: HotWallItem[] = (() => {
    if (effectiveCategory !== 'all') {
      return categoryItems[effectiveCategory]
        .slice(0, 18)
        .map((data, index) => ({
          key: effectiveCategory + '-' + (data.id ?? index) + '-' + (data.source || ''),
          category: effectiveCategory,
          data,
        }));
    }

    const seen = new Set<string>();
    const buckets = availableCategories.map(({ id }) =>
      categoryItems[id]
        .slice(0, 12)
        .map((data, index) => ({
          key: id + '-' + (data.id ?? index) + '-' + (data.source || ''),
          category: id,
          data,
        }))
        .filter((item) => {
          if (seen.has(item.key)) return false;
          seen.add(item.key);
          return true;
        })
    );
    const merged: HotWallItem[] = [];
    const maxLength = Math.max(0, ...buckets.map((bucket) => bucket.length));
    for (let index = 0; index < maxLength; index += 1) {
      buckets.forEach((bucket) => {
        const item = bucket[index];
        if (item) merged.push(item as HotWallItem);
      });
    }
    return merged;
  })();

  const activeCategoryHref =
    effectiveCategory === 'all'
      ? '/catalog'
      : HOT_CATEGORIES.find(({ id }) => id === effectiveCategory)?.href || '/catalog';

  const renderHotCard = (item: HotWallItem) => {
    if (item.category === 'duanju') {
      return (
        <div key={item.key} className='cinema-home-card cinema-hot-card'>
          <ShortDramaCard item={item.data} />
        </div>
      );
    }

    const data = item.data;
    const videoType = item.category === 'movie' ? 'movie' : 'tv';
    return (
      <div
        key={item.key}
        {...preview(data, videoType)}
        className='cinema-home-card cinema-hot-card'
      >
        <VideoCard
          id={data.id}
          poster={data.poster}
          title={data.title}
          year={data.year}
          rate={data.rate}
          type={videoType}
          from='douban'
          douban_id={data.id ? parseInt(data.id) : undefined}
        />
      </div>
    );
  };

  const featuredMovie = hotMovies[0];
  const featuredShow = hotTvShows[0];
  const fallbackFeature: CinemaFeature | undefined = featuredMovie
    ? { ...featuredMovie, doubanId: Number(featuredMovie.id), type: 'movie' }
    : featuredShow
    ? { ...featuredShow, doubanId: Number(featuredShow.id), type: 'tv' }
    : undefined;

  return (
    <PageLayout homeLayout>
      <FireworksCanvas />
      <div className='cinema-home'>
        <div
          className='cinema-home-feature'
          onMouseEnter={() => setHeroHovered(true)}
          onMouseLeave={() => setHeroHovered(false)}
        >
          <CinemaHero
            feature={selection || features[slide] || fallbackFeature}
            title={siteName}
            loading={loading}
            ambientPoster
          />
        </div>
        <div className='cinema-home-sections'>
          <section className='cinema-hot-section' aria-label='热播聚合'>
            <div className='cinema-hot-head'>
              <div>
                <h2>热播推荐</h2>
                <p className='cinema-hot-subtitle'>
                  聚合剧集、电影、综艺、动漫、纪录片、短剧热播内容
                </p>
              </div>
              <Link href={activeCategoryHref} className='cinema-hot-more'>
                更多
                <ChevronRight size={16} aria-hidden='true' />
              </Link>
            </div>

            <div className='cinema-hot-tabs scrollbar-hide' role='group' aria-label='热播分类'>
              <button
                type='button'
                className='cinema-hot-tab'
                aria-pressed={effectiveCategory === 'all'}
                onClick={() => setActiveCategory('all')}
              >
                全部
              </button>
              {availableCategories.map((category) => (
                <button
                  key={category.id}
                  type='button'
                  className='cinema-hot-tab'
                  aria-pressed={effectiveCategory === category.id}
                  onClick={() => setActiveCategory(category.id)}
                >
                  {category.label}
                </button>
              ))}
            </div>

            {loading ? (
              <div className='cinema-hot-wall' aria-hidden='true'>
                {Array.from({ length: 18 }).map((_, index) => (
                  <div key={index} className='cinema-home-card cinema-hot-card'>
                    <div className='aspect-[2/3] rounded-2xl bg-gray-200 animate-pulse mb-2 dark:bg-gray-700' />
                    <div className='h-4 w-3/4 rounded bg-gray-200 animate-pulse dark:bg-gray-700' />
                  </div>
                ))}
              </div>
            ) : wallItems.length > 0 ? (
              <div className='cinema-hot-wall'>{wallItems.map(renderHotCard)}</div>
            ) : (
              <p className='cinema-hot-empty'>暂无热播内容，请稍后再试</p>
            )}
          </section>
        </div>
      </div>

      {/* HTTP 环境警告弹窗 */}
      {showHttpWarning && (
        <HttpWarningDialog onClose={() => setShowHttpWarning(false)} />
      )}

      {/* 公告弹窗 */}
      {showAnnouncement && (
        <div className='fixed inset-0 bg-black bg-opacity-50 z-50 flex items-center justify-center p-4'>
          <div className='bg-white dark:bg-gray-800 rounded-lg shadow-xl max-w-md w-full p-6'>
            <h3 className='text-lg font-semibold text-gray-900 dark:text-gray-100 mb-3'>
              公告
            </h3>
            <div className='text-gray-700 dark:text-gray-300 mb-4 whitespace-pre-wrap'>
              {announcement}
            </div>
            <button
              onClick={() => handleCloseAnnouncement(announcement || '')}
              className='w-full px-4 py-2 bg-blue-600 hover:bg-blue-700 text-white rounded-lg transition-colors'
            >
              知道了
            </button>
          </div>
        </div>
      )}

    </PageLayout>
  );
}

export default function Home() {
  return (
    <Suspense>
      <HomeClient />
    </Suspense>
  );
}
