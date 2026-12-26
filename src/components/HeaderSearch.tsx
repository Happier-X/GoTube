'use client';

import { Clock, Search, X } from 'lucide-react';
import { useRouter } from 'next/navigation';
import { useEffect, useRef, useState } from 'react';

import { addSearchHistory, getSearchHistory } from '@/lib/db.client';
import { getDoubanCategories } from '@/lib/douban.client';
import type { DoubanItem } from '@/lib/types';

type Option = { title: string; id?: string; year?: string; type?: string };

async function hotTitles() {
  const lists = await Promise.all(
    ['tv', 'movie'].map(async (kind) => {
      const tv = kind === 'tv';
      try {
        const key = tv ? 'homepage_tvshows' : 'homepage_movies';
        const cached = JSON.parse(localStorage.getItem(key) || 'null');
        if (
          Array.isArray(cached?.data) &&
          Date.now() - cached.timestamp < 3600000
        ) {
          return cached.data as DoubanItem[];
        }
      } catch {
        // Storage can be unavailable in private browsing.
      }
      const result = await getDoubanCategories({
        kind: tv ? 'tv' : 'movie',
        category: tv ? 'tv' : '热门',
        type: tv ? 'tv' : '全部',
        pageLimit: 12,
      }).catch(() => null);
      return result?.list || [];
    })
  );
  const titles = new Set<string>();
  for (let i = 0; i < 10; i++) {
    for (const list of lists) {
      if (list[i]?.title) titles.add(list[i].title);
    }
  }
  return Array.from(titles).slice(0, 10);
}

async function suggest(query: string, signal: AbortSignal): Promise<Option[]> {
  const q = encodeURIComponent(query);
  const response = await fetch('/api/douban/search?q=' + q, { signal });
  const items: Option[] = response.ok ? (await response.json()).data : [];
  if (Array.isArray(items) && items.length) {
    return items
      .filter((item) => item.title && /^\d+$/.test(item.id || ''))
      .slice(0, 8);
  }
  const fallback = await fetch('/api/search/suggestions?q=' + q, { signal });
  if (!fallback.ok) return [];
  return (await fallback.json()).suggestions
    .slice(0, 8)
    .map(({ text }: { text: string }) => ({ title: text }));
}

export default function HeaderSearch({
  currentQuery,
}: {
  currentQuery: string;
}) {
  const router = useRouter();
  const input = useRef<HTMLInputElement>(null);
  const [value, setValue] = useState(currentQuery);
  const [open, setOpen] = useState(false);
  const [active, setActive] = useState(-1);
  const [history, setHistory] = useState<string[]>([]);
  const [hot, setHot] = useState<string[]>([]);
  const popularRequest = useRef<Promise<string[]> | null>(null);
  const [results, setResults] = useState<Option[]>([]);
  const [pending, setPending] = useState(false);
  const query = value.trim();
  const options: Option[] = query
    ? results
    : [...history, ...hot].map((title) => ({ title }));

  useEffect(() => {
    const shortcut = (e: KeyboardEvent) => {
      if (
        e.defaultPrevented ||
        e.isComposing ||
        document.querySelector('[role="dialog"],[role="menu"]')
      )
        return;
      const typing = (e.target as HTMLElement)?.matches?.(
        'input,textarea,[contenteditable=true]'
      );
      if (
        (e.key === '/' && !typing) ||
        ((e.ctrlKey || e.metaKey) && e.key.toLowerCase() === 'k')
      ) {
        e.preventDefault();
        input.current?.focus();
        input.current?.select();
      }
    };
    document.addEventListener('keydown', shortcut);
    return () => document.removeEventListener('keydown', shortcut);
  }, []);

  useEffect(() => {
    if (!open) return;
    const controller = new AbortController();
    const { signal } = controller;
    setPending(true);
    setActive(-1);
    if (!query) {
      Promise.all([
        getSearchHistory().catch(() => []),
        (popularRequest.current ??= hotTitles()),
      ]).then(([recent, popular]) => {
        if (signal.aborted) return;
        setHistory(recent.slice(0, 5));
        setHot(popular);
        setPending(false);
      });
      return () => controller.abort();
    }
    const timer = window.setTimeout(async () => {
      const matches = await suggest(query, signal).catch(() => []);
      if (!signal.aborted) {
        setResults(matches);
        setPending(false);
      }
    }, 220);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [open, query]);

  const dismiss = () => {
    setOpen(false);
    setActive(-1);
    setValue(currentQuery);
    input.current?.blur();
  };

  const choose = (item?: Option) => {
    const title = item?.title || query;
    dismiss();
    if (item?.id) {
      void addSearchHistory(title).catch(() => undefined);
      const params = new URLSearchParams({ douban_id: item.id, title });
      if (item.year) params.set('year', item.year);
      router.push('/detail?' + params);
    } else {
      router.push(title ? '/search?q=' + encodeURIComponent(title) : '/search');
    }
  };

  return (
    <form
      className='cinema-home-search'
      role='search'
      onSubmit={(e) => {
        e.preventDefault();
        choose(options[active]);
      }}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget)) dismiss();
      }}
    >
      <label className='cinema-search-field'>
        <Search size={17} aria-hidden />
        <input
          type='search'
          ref={input}
          value={value}
          placeholder='搜索影片'
          aria-label='搜索影片'
          autoComplete='off'
          spellCheck={false}
          enterKeyHint='search'
          role='combobox'
          aria-expanded={open}
          aria-controls='header-options'
          aria-autocomplete='list'
          aria-activedescendant={
            active >= 0 ? 'header-option-' + active : undefined
          }
          onFocus={() => setOpen(true)}
          onChange={(e) => {
            if (query !== e.target.value.trim()) setResults([]);
            setValue(e.target.value);
            setActive(-1);
          }}
          onKeyDown={(e) => {
            if (e.nativeEvent.isComposing) return;
            if (e.key === 'Escape') {
              e.preventDefault();
              dismiss();
              return;
            }
            const step =
              e.key === 'ArrowDown' ? 1 : e.key === 'ArrowUp' ? -1 : 0;
            if (!step || !options.length) return;
            e.preventDefault();
            const next =
              active < 0
                ? step > 0
                  ? 0
                  : options.length - 1
                : (active + step + options.length) % options.length;
            setActive(next);
            document
              .getElementById('header-option-' + next)
              ?.scrollIntoView({ block: 'nearest' });
          }}
        />
        {!value && !open && <kbd>Ctrl K</kbd>}
        {value && (
          <button
            type='button'
            tabIndex={-1}
            aria-label='清空搜索'
            onMouseDown={(e) => e.preventDefault()}
            onClick={() => {
              setValue('');
              setActive(-1);
              input.current?.focus();
            }}
          >
            <X size={16} />
          </button>
        )}
      </label>
      {open && (
        <div
          className='cinema-search-popover'
          role='listbox'
          id='header-options'
          aria-label='搜索建议'
          onMouseDown={(e) => e.preventDefault()}
        >
          {options.map((item, index) => (
            <div key={index + item.title}>
              {!query && index === 0 && history.length > 0 && <h3>搜索历史</h3>}
              {!query && index === history.length && <h3>热门推荐</h3>}
              <button
                type='button'
                role='option'
                tabIndex={-1}
                aria-selected={active === index}
                id={'header-option-' + index}
                onClick={() => choose(item)}
                onPointerMove={() => setActive(index)}
              >
                {query ? (
                  <Search size={15} />
                ) : index < history.length ? (
                  <Clock size={15} />
                ) : (
                  <b data-top={index - history.length < 3}>
                    {index - history.length + 1}
                  </b>
                )}
                <span className='truncate'>{item.title}</span>
                {item.year && <small>{item.year}</small>}
              </button>
            </div>
          ))}
          {!options.length && (
            <p>
              {pending
                ? '加载中…'
                : query
                ? '暂无联想结果，按回车全站搜索'
                : '输入片名开始搜索'}
            </p>
          )}
        </div>
      )}
    </form>
  );
}
