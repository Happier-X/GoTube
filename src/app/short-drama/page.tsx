/* eslint-disable react-hooks/exhaustive-deps */

'use client';

import { ChevronDown, ChevronUp, Search, X } from 'lucide-react';
import { useSearchParams } from 'next/navigation';
import { FormEvent, Suspense, useEffect, useRef, useState } from 'react';

import type {
  ShortDramaFilterOption,
  ShortDramaFilterRow,
  ShortDramaItem,
} from '@/lib/short-drama/types';

import PageLayout from '@/components/PageLayout';
import ShortDramaCard from '@/components/ShortDramaCard';

type ProviderId = 'dongpian' | 'hongguo' | 'fanqie';
type ViewMode = 'feed' | 'rank' | 'search';
type ProviderInfo = { available: boolean; label: string };

const DEFAULT_PROVIDERS: Record<ProviderId, ProviderInfo> = {
  dongpian: { available: true, label: '懂片帝' },
  hongguo: { available: true, label: '红果' },
  fanqie: { available: false, label: '番茄' },
};

const PROVIDER_ORDER: ProviderId[] = ['dongpian', 'hongguo', 'fanqie'];

const DONGPAN_AREAS = [
  { label: '全部地区', value: '' },
  { label: '中国大陆', value: '中国大陆' },
  { label: '中国香港', value: '中国香港' },
  { label: '中国台湾', value: '中国台湾' },
  { label: '美国', value: '美国' },
  { label: '韩国', value: '韩国' },
  { label: '日本', value: '日本' },
  { label: '英国', value: '英国' },
  { label: '泰国', value: '泰国' },
];

const DONGPAN_YEARS = [
  { label: '全部年份', value: '' },
  { label: '2026', value: '2026' },
  { label: '2025', value: '2025' },
  { label: '2024', value: '2024' },
  { label: '2023', value: '2023' },
  { label: '2022', value: '2022' },
  { label: '2021', value: '2021' },
  { label: '2020', value: '2020' },
];

const DONGPAN_SORTS = [
  { label: '热播', value: 'trending' },
  { label: '最热', value: 'heat_desc' },
  { label: '最新更新', value: 'updated_desc' },
  { label: '年份', value: 'year_desc' },
];

const ShortFilterRow = ({
  row,
  value,
  onChange,
}: {
  row: ShortDramaFilterRow;
  value: string;
  onChange: (value: string) => void;
}) => {
  const [isDesktop, setIsDesktop] = useState(false);
  const [expanded, setExpanded] = useState(false);

  useEffect(() => {
    const media = window.matchMedia('(min-width: 768px)');
    const sync = () => setIsDesktop(media.matches);
    sync();
    media.addEventListener('change', sync);
    return () => media.removeEventListener('change', sync);
  }, []);

  const limit = row.key === 'genre' ? 6 : 12;
  const options = row.options;
  const shown = isDesktop && !expanded ? options.slice(0, limit) : options;
  const selectedOption = value ? options.find((option) => option.value === value) : undefined;
  const visible: ShortDramaFilterOption[] =
    selectedOption && !shown.some((option) => option.value === value)
      ? [...shown, selectedOption]
      : shown;
  const canExpand = isDesktop && options.length > limit;
  const label = row.name.replace(/^全部/, '') || row.name;

  return (
    <div className='cinema-channel-filter-row' data-expanded={expanded}>
      <span className='cinema-channel-filter-label'>{label}</span>
      <div
        className='cinema-channel-filter-options scrollbar-hide'
        role='group'
        aria-label={label}
      >
        <button
          type='button'
          className='cinema-channel-filter-pill'
          aria-pressed={!value}
          onClick={() => onChange('')}
        >
          全部
        </button>
        {visible.map((option) => (
          <button
            key={option.value}
            type='button'
            className='cinema-channel-filter-pill'
            aria-pressed={value === option.value}
            onClick={() => onChange(value === option.value ? '' : option.value)}
          >
            {option.name}
          </button>
        ))}
        {canExpand ? (
          <button
            type='button'
            className='cinema-channel-filter-expand'
            aria-expanded={expanded}
            onClick={() => setExpanded((current) => !current)}
          >
            {expanded ? '收起' : '展开'}
            {expanded ? (
              <ChevronUp size={14} aria-hidden='true' />
            ) : (
              <ChevronDown size={14} aria-hidden='true' />
            )}
          </button>
        ) : null}
      </div>
    </div>
  );
};

const PlainOptionRow = ({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: Array<{ label: string; value: string }>;
  value: string;
  onChange: (value: string) => void;
}) => (
  <div className='cinema-channel-filter-row'>
    <span className='cinema-channel-filter-label'>{label}</span>
    <div
      className='cinema-channel-filter-options scrollbar-hide'
      role='group'
      aria-label={label}
    >
      {options.map((option) => (
        <button
          key={option.value}
          type='button'
          className='cinema-channel-filter-pill'
          aria-pressed={value === option.value}
          onClick={() => onChange(option.value)}
        >
          {option.label}
        </button>
      ))}
    </div>
  </div>
);

function ShortDramaPageClient() {
  const searchParams = useSearchParams();
  const initialQuery = (searchParams.get('q') || '').trim();
  const [providers, setProviders] = useState<Record<ProviderId, ProviderInfo>>(DEFAULT_PROVIDERS);
  const [provider, setProvider] = useState<ProviderId>('dongpian');
  const [mode, setMode] = useState<ViewMode>(initialQuery ? 'search' : 'feed');
  const [dongpianFilters, setDongpianFilters] = useState({
    area: '',
    year: '',
    sort: 'trending',
  });
  const [filterPanel, setFilterPanel] = useState<ShortDramaFilterRow[]>([]);
  const [selections, setSelections] = useState<Record<string, string[]>>({});
  const [searchInput, setSearchInput] = useState(initialQuery);
  const [submittedQuery, setSubmittedQuery] = useState(initialQuery);
  const [items, setItems] = useState<ShortDramaItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [cursor, setCursor] = useState<string | undefined>();
  const [nextOffset, setNextOffset] = useState<number | undefined>();
  const [error, setError] = useState('');
  const requestIdRef = useRef(0);

  useEffect(() => {
    let cancelled = false;
    fetch('/api/short-drama?action=status')
      .then((response) => response.json())
      .then((result) => {
        if (!cancelled && result?.code === 200 && result.data?.providers) {
          setProviders({ ...DEFAULT_PROVIDERS, ...result.data.providers });
        }
      })
      .catch(() => undefined);
    fetch('/api/short-drama?action=filters')
      .then((response) => response.json())
      .then((result) => {
        if (!cancelled && result?.code === 200 && Array.isArray(result.data)) {
          setFilterPanel(result.data);
        }
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, []);

  const filterActive = Object.values(selections).some((values) => values.length > 0);
  const dongpianFilterActive = Boolean(
    dongpianFilters.area ||
      dongpianFilters.year ||
      dongpianFilters.sort !== 'trending'
  );
  const action: 'feed' | 'rank' | 'search' | 'filter' =
    mode === 'search' && submittedQuery
      ? 'search'
      : mode === 'rank' && provider === 'hongguo'
        ? 'rank'
        : mode === 'feed' && provider === 'hongguo' && filterActive
          ? 'filter'
          : mode === 'feed' && provider === 'dongpian'
            ? 'filter'
          : 'feed';

  const buildQuery = (actionName: string, includeCursor = false) => {
    const params = new URLSearchParams();
    params.set('action', actionName);
    params.set('provider', provider);
    if (actionName === 'search') params.set('q', submittedQuery);
    if (actionName === 'filter') {
      if (provider === 'dongpian') {
        if (dongpianFilters.area) params.set('area', dongpianFilters.area);
        if (dongpianFilters.year) params.set('year', dongpianFilters.year);
        params.set('sort', dongpianFilters.sort);
      } else {
        params.set('selections', JSON.stringify(selections));
      }
    }
    if (includeCursor) {
      if (cursor) params.set('cursor', cursor);
      else if (nextOffset !== undefined) params.set('cursor', String(nextOffset));
    }
    return params.toString();
  };

  const requestKey = JSON.stringify({
    action,
    provider,
    dongpianFilters:
      action === 'filter' && provider === 'dongpian' ? dongpianFilters : null,
    submittedQuery: action === 'search' ? submittedQuery : '',
    selections: action === 'filter' ? selections : {},
  });

  useEffect(() => {
    const requestId = ++requestIdRef.current;
    setLoading(true);
    setError('');
    setItems([]);
    setHasMore(false);
    setCursor(undefined);
    setNextOffset(undefined);
    fetch(`/api/short-drama?${buildQuery(action)}`)
      .then((response) => response.json())
      .then((result) => {
        if (requestId !== requestIdRef.current) return;
        if (result?.code !== 200) throw new Error(result?.error || '短剧加载失败');
        const data = result.data || {};
        setItems(Array.isArray(data.items) ? data.items : []);
        setHasMore(Boolean(data.hasMore));
        setCursor(data.cursor || undefined);
        setNextOffset(typeof data.nextOffset === 'number' ? data.nextOffset : undefined);
        setLoading(false);
      })
      .catch((reason) => {
        if (requestId !== requestIdRef.current) return;
        setError(reason instanceof Error ? reason.message : '短剧加载失败');
        setItems([]);
        setHasMore(false);
        setLoading(false);
      });
  }, [requestKey]);

  const loadMore = async () => {
    if (loading || loadingMore || !hasMore) return;
    const requestId = requestIdRef.current;
    setLoadingMore(true);
    try {
      const response = await fetch(`/api/short-drama?${buildQuery(action, true)}`);
      const result = await response.json();
      if (requestId !== requestIdRef.current) return;
      if (result?.code !== 200) throw new Error(result?.error || '加载更多失败');
      const data = result.data || {};
      const incoming: ShortDramaItem[] = Array.isArray(data.items) ? data.items : [];
      setItems((previous) => {
        const seen = new Set(previous.map((item) => `${item.provider}-${item.id}`));
        return [
          ...previous,
          ...incoming.filter((item) => {
            const key = `${item.provider}-${item.id}`;
            if (seen.has(key)) return false;
            seen.add(key);
            return true;
          }),
        ];
      });
      setHasMore(Boolean(data.hasMore));
      setCursor(data.cursor || undefined);
      setNextOffset(typeof data.nextOffset === 'number' ? data.nextOffset : undefined);
    } catch {
      setHasMore(false);
    } finally {
      if (requestId === requestIdRef.current) setLoadingMore(false);
    }
  };

  const handleSearch = (event: FormEvent<HTMLFormElement>) => {
    event.preventDefault();
    const query = searchInput.trim();
    if (!query) {
      setSubmittedQuery('');
      if (mode === 'search') setMode('feed');
      return;
    }
    setSubmittedQuery(query);
    setMode('search');
  };

  const handleProviderChange = (next: ProviderId) => {
    if (!providers[next].available || next === provider) return;
    setProvider(next);
    setMode('feed');
    setSelections({});
    setDongpianFilters({ area: '', year: '', sort: 'trending' });
    setSubmittedQuery('');
    setSearchInput('');
  };

  const handleModeChange = (next: ViewMode) => {
    if (next === 'rank' && provider !== 'hongguo') return;
    setMode(next);
    setSubmittedQuery('');
    setSearchInput('');
  };

  const handleFilterChange = (rowKey: string, value: string) => {
    setSelections((previous) => {
      const next = { ...previous };
      if (value) next[rowKey] = [value];
      else delete next[rowKey];
      return next;
    });
  };

  const showFilters = provider === 'hongguo' && mode === 'feed' && filterPanel.length > 0;

  return (
    <PageLayout activePath='/short-drama'>
      <div className='cinema-channel short-drama-channel'>
        <header className='cinema-channel-head'>
          <h1 className='cinema-channel-title'>短剧</h1>
          <div className='cinema-channel-sorts' role='group' aria-label='短剧视图'>
            <button
              type='button'
              className='cinema-channel-sort'
              aria-pressed={mode === 'feed' || mode === 'search'}
              onClick={() => handleModeChange('feed')}
            >
              推荐
            </button>
            <button
              type='button'
              className='cinema-channel-sort'
              aria-pressed={mode === 'rank'}
              disabled={provider !== 'hongguo'}
              onClick={() => handleModeChange('rank')}
            >
              榜单
            </button>
          </div>
        </header>

        <div className='cinema-channel-filters'>
          <div className='cinema-channel-filter-row'>
            <span className='cinema-channel-filter-label'>来源</span>
            <div className='cinema-channel-filter-options' role='group' aria-label='短剧来源'>
              {PROVIDER_ORDER.map((item) => (
                <button
                  key={item}
                  type='button'
                  className='cinema-channel-filter-pill'
                  aria-pressed={provider === item}
                  disabled={!providers[item].available}
                  title={
                    !providers[item].available
                      ? '番茄短剧需要配置 FANQIE_API_URL 与 FANQIE_API_TOKEN'
                      : undefined
                  }
                  onClick={() => handleProviderChange(item)}
                >
                  {providers[item].label}
                  {!providers[item].available ? '（未配置）' : ''}
                </button>
              ))}
            </div>
          </div>

          <div className='cinema-channel-filter-row'>
            <span className='cinema-channel-filter-label'>搜索</span>
            <form className='short-drama-search' onSubmit={handleSearch} role='search'>
              <Search size={16} aria-hidden='true' />
              <input
                type='text'
                value={searchInput}
                onChange={(event) => setSearchInput(event.target.value)}
                placeholder={`搜索${providers[provider].label}短剧`}
                aria-label='搜索短剧'
                autoComplete='off'
              />
              {searchInput ? (
                <button
                  type='button'
                  className='short-drama-search-clear'
                  aria-label='清除搜索'
                  onClick={() => {
                    setSearchInput('');
                    setSubmittedQuery('');
                    if (mode === 'search') setMode('feed');
                  }}
                >
                  <X size={15} aria-hidden='true' />
                </button>
              ) : null}
              <button type='submit' className='short-drama-search-submit'>
                搜索
              </button>
            </form>
          </div>

          {provider === 'dongpian' && mode === 'feed' ? (
            <>
              <PlainOptionRow
                label='地区'
                options={DONGPAN_AREAS}
                value={dongpianFilters.area}
                onChange={(area) =>
                  setDongpianFilters((previous) => ({ ...previous, area }))
                }
              />
              <PlainOptionRow
                label='年份'
                options={DONGPAN_YEARS}
                value={dongpianFilters.year}
                onChange={(year) =>
                  setDongpianFilters((previous) => ({ ...previous, year }))
                }
              />
              <PlainOptionRow
                label='排序'
                options={DONGPAN_SORTS}
                value={dongpianFilters.sort}
                onChange={(sort) =>
                  setDongpianFilters((previous) => ({ ...previous, sort }))
                }
              />
            </>
          ) : null}

          {showFilters &&
            filterPanel.map((row) => (
              <ShortFilterRow
                key={row.key}
                row={row}
                value={selections[row.key]?.[0] || ''}
                onChange={(value) => handleFilterChange(row.key, value)}
              />
            ))}
        </div>

        {mode === 'search' && submittedQuery ? (
          <div className='short-drama-search-info'>
            <span>
              “{submittedQuery}” 的搜索结果
            </span>
            <button
              type='button'
              onClick={() => {
                setMode('feed');
                setSubmittedQuery('');
                setSearchInput('');
              }}
            >
              清除搜索
            </button>
          </div>
        ) : filterActive && provider === 'hongguo' && mode === 'feed' ? (
          <div className='short-drama-search-info'>
            <span>已应用筛选条件</span>
            <button type='button' onClick={() => setSelections({})}>
              重置筛选
            </button>
          </div>
        ) : dongpianFilterActive && provider === 'dongpian' && mode === 'feed' ? (
          <div className='short-drama-search-info'>
            <span>已应用筛选条件</span>
            <button
              type='button'
              onClick={() => setDongpianFilters({ area: '', year: '', sort: 'trending' })}
            >
              重置筛选
            </button>
          </div>
        ) : null}

        {error ? (
          <div className='cinema-channel-empty' role='alert'>
            {error}
          </div>
        ) : loading ? (
          <div className='cinema-channel-grid short-drama-grid'>
            {Array.from({ length: 18 }).map((_, index) => (
              <div key={index} className='short-drama-card short-drama-skeleton' aria-hidden='true'>
                <div className='short-drama-poster animate-pulse' />
                <div className='short-drama-title mt-2 h-4 w-4/5 animate-pulse rounded bg-gray-200 dark:bg-gray-700' />
              </div>
            ))}
          </div>
        ) : items.length > 0 ? (
          <div className='cinema-channel-grid short-drama-grid'>
            {items.map((item) => (
              <ShortDramaCard key={`${item.provider}-${item.id}`} item={item} />
            ))}
          </div>
        ) : (
          <p className='cinema-channel-empty'>暂无短剧内容</p>
        )}

        {!loading && !error && items.length > 0 && hasMore && (
          <div className='cinema-channel-more'>
            <button type='button' onClick={() => void loadMore()} disabled={loadingMore}>
              {loadingMore ? '加载中…' : '加载更多'}
            </button>
          </div>
        )}
      </div>
    </PageLayout>
  );
}

export default function ShortDramaPage() {
  return (
    <Suspense>
      <ShortDramaPageClient />
    </Suspense>
  );
}
