'use client';

import { ChevronRight } from 'lucide-react';
import Link from 'next/link';
import { Suspense, useEffect, useState } from 'react';

import { getDoubanCategories, getDoubanRecommends } from '@/lib/douban.client';
import type { DoubanItem, SearchResult } from '@/lib/types';

import { catalogCategories } from '@/components/CinemaNavigation';
import PageLayout from '@/components/PageLayout';
import ScrollableRow from '@/components/ScrollableRow';
import VideoCard from '@/components/VideoCard';

type CatalogItem = DoubanItem | SearchResult;

type Category = (typeof catalogCategories)[number];

async function loadCategory(type: Category['type'], signal: AbortSignal): Promise<CatalogItem[]> {
  if (type === 'duanju') {
    const response = await fetch('/api/duanju/recommends', { signal });
    if (!response.ok) throw new Error('短剧加载失败');
    const result = await response.json();
    if (result.code !== 200 || !Array.isArray(result.data)) throw new Error('短剧加载失败');
    return result.data;
  }

  const result = type === 'anime'
    ? await getDoubanRecommends({ kind: 'tv', category: '动画', format: '电视剧' })
    : await getDoubanCategories(
        type === 'movie'
          ? { kind: 'movie', category: '热门', type: '全部' }
          : { kind: 'tv', category: type, type }
      );
  if (result.code !== 200) throw new Error(result.message);
  return result.list;
}

function CategoryRow({ label, href, type }: Category) {
  const [items, setItems] = useState<CatalogItem[]>();
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    loadCategory(type, controller.signal).then(
      (list) => { if (!controller.signal.aborted) setItems(list); },
      () => { if (!controller.signal.aborted) setFailed(true); }
    );
    return () => controller.abort();
  }, [type]);

  return (
    <section className='mb-6'>
      <h2 className='mb-2 text-lg font-semibold'>
        <Link href={href} className='inline-flex items-center gap-1'>
          {label}<ChevronRight size={18} aria-hidden='true' />
        </Link>
      </h2>
      {items?.length ? (
        <ScrollableRow bottomPadding='pb-6'>
          {items.map((item) => (
            <div key={item.id} className='w-28 shrink-0 sm:w-40'>
              {'source' in item ? (
                <VideoCard
                  {...item}
                  type='tv'
                  from='search'
                  isDuanju
                  episodes={item.episodes.length}
                  cmsData={item}
                />
              ) : (
                <VideoCard
                  {...item}
                  from='douban'
                  type={type === 'movie' ? 'movie' : ''}
                  douban_id={Number(item.id)}
                />
              )}
            </div>
          ))}
        </ScrollableRow>
      ) : (
        <p role='status' className='py-4 text-sm text-gray-500 dark:text-gray-400'>
          {failed ? '推荐加载失败，可点击分类查看' : items ? '暂无推荐' : '加载中…'}
        </p>
      )}
    </section>
  );
}

function Catalog() {
  const [advanced, setAdvanced] = useState(false);
  const [custom, setCustom] = useState(false);
  useEffect(() => {
    setAdvanced(Boolean(window.RUNTIME_CONFIG?.ADVANCED_RECOMMENDATION_ENABLED));
    setCustom(Boolean(window.RUNTIME_CONFIG?.CUSTOM_CATEGORIES?.length));
  }, []);

  return (
    <PageLayout activePath='/catalog'>
      <div className='ui-page pt-4'>
        {catalogCategories.map((category) => <CategoryRow key={category.href} {...category} />)}
        <div className='flex gap-3'>
          {advanced && <Link className='ui-pill' href='/advanced-recommendation'>高级推荐</Link>}
          {custom && <Link className='ui-pill' href='/douban?type=custom'>自定义</Link>}
        </div>
      </div>
    </PageLayout>
  );
}

export default function CatalogPage() {
  return <Suspense><Catalog /></Suspense>;
}
