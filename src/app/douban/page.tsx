/* eslint-disable react-hooks/exhaustive-deps */

'use client';

import { ChevronDown, ChevronUp } from 'lucide-react';
import { useSearchParams } from 'next/navigation';
import { Suspense, useCallback, useEffect, useRef, useState } from 'react';

import { getDoubanRecommends } from '@/lib/douban.client';
import type { DoubanItem } from '@/lib/types';

import DoubanCardSkeleton from '@/components/DoubanCardSkeleton';
import PageLayout from '@/components/PageLayout';
import VideoCard from '@/components/VideoCard';

type ChannelMode = 'tv' | 'movie' | 'show' | 'anime' | 'doc';
type SortValue = 'U' | 'R' | 'S';

const PAGE_SIZE = 25;
const firstPages = new Map<string, { list: DoubanItem[]; hasMore: boolean; timestamp: number }>();
const pendingLists = new Map<string, Promise<DoubanItem[] | null>>();

function loadList(params: Parameters<typeof getDoubanRecommends>[0]) {
  const key = JSON.stringify(params);
  const pending = pendingLists.get(key);
  if (pending) return pending;
  const request = getDoubanRecommends(params)
    .then(result => result.code === 200 && Array.isArray(result.list) ? result.list : null)
    .catch(() => null)
    .finally(() => pendingLists.delete(key));
  pendingLists.set(key, request);
  return request;
}

const words = (value: string) => value.split(/\s+/).filter(Boolean);

const SORT_OPTIONS: Array<{ label: string; value: SortValue }> = [
  { label: '最热', value: 'U' },
  { label: '最新', value: 'R' },
  { label: '高分', value: 'S' },
];

// 以下筛选词表与 PandaTv 的频道筛选词表保持一致
const GENRES: Record<ChannelMode, string[]> = {
  tv: words(`剧情 爱情 喜剧 悬疑 古装 都市 家庭 犯罪 刑侦 奇幻 科幻 武侠 仙侠 玄幻 历史 战争 年代 青春 校园 职场
    动作 谍战 军旅 抗战 医疗 律政 商战 农村 宫廷 宫斗 权谋 穿越 重生 甜宠 偶像 励志 探案 推理 惊悚 恐怖
    冒险 警匪 黑帮 反腐 民国 革命 神话 女性 婚姻 亲情 友情 成长 治愈 现实 社会 复仇 创业 运动 音乐
    传记 灾难 丧尸 吸血鬼 超级英雄 政治 西部 情景喜剧 黑色幽默 迷你剧 小说改编`),
  movie: words(`剧情 喜剧 爱情 动作 科幻 悬疑 犯罪 惊悚 恐怖 冒险 奇幻 动画 战争 历史 传记 音乐 歌舞 武侠 古装 灾难
    西部 家庭 儿童 运动 青春 校园 文艺 纪录片 短片 黑色幽默 公路 警匪 黑帮 功夫 谍战 特工 间谍 推理 侦探 烧脑
    反转 心理 人性 社会 现实 女性 励志 治愈 温情 亲情 友情 成长 浪漫 搞笑 魔幻 史诗 神话 超级英雄 漫威 DC
    迪士尼 皮克斯 吉卜力 丧尸 吸血鬼 怪物 灵异 外星人 机器人 人工智能 太空 末日 赛博朋克 穿越 恐龙 复仇 监狱 越狱
    律政 政治 宗教 军事 二战 抗战 赛车 美食 旅行 艺术 戏曲 默片 cult 黑色电影 独立电影 小说改编 真实事件改编 经典
    都市 农村 职场 医疗 年代 宫廷`),
  anime: words(`热血 冒险 搞笑 恋爱 校园 日常 治愈 奇幻 科幻 悬疑 推理 战斗 动作 机甲 机器人 运动 竞技 音乐 偶像 魔法
    魔幻 穿越 历史 战争 神话 武侠 玄幻 修仙 仙侠 古风 国风 青春 励志 成长 少女 百合 耽美 萌 喜剧
    爱情 家庭 儿童 少儿 亲子 童话 动物 科普 感人 温情 催泪 致郁 恐怖 惊悚 犯罪 侦探 吸血鬼 妖怪 忍者 超能力
    赛博朋克 太空 游戏 特摄 漫画改编 游戏改编 原创 泡面番 OVA 定格动画 3D 迪士尼 皮克斯 吉卜力 梦工厂 漫威 DC 高达
    柯南 哆啦A梦 黑色幽默 文艺 哲学 人性`),
  show: words(`真人秀 脱口秀 音乐 喜剧 搞笑 旅行 竞技 选秀 访谈 谈话 舞蹈 街舞 说唱 乐队 嘻哈 亲子 萌娃 恋爱 情感 职场
    文化 生活 游戏 推理 悬疑 密室 生存 偶像 明星 时尚 运动 体育 篮球 足球 汽车 辩论 演讲 表演 演技 相声
    文学 诗词 传统文化 纪实 历史 艺术 教育 歌舞 家庭 爱情 冒险 探险 自然 宠物 励志 治愈 成长 青春 校园 社会
    女性 军事`),
  doc: words(`自然 人文 社会 历史 美食 饮食 地理 科学 宇宙 天文 太空 动物 植物 海洋 生态 环保 艺术 音乐 摇滚 舞蹈
    传记 人物 运动 体育 足球 军事 战争 二战 考古 文物 博物馆 建筑 设计 摄影 旅行 探险 犯罪 医疗 医学 健康
    教育 经济 金融 商业 政治 科技 文化 文学 生活 纪实 真实 宗教 哲学 心理 城市 农村 女性 儿童 家庭 灾难
    生物 人类 生命 时尚 新闻 传统 航空 物理 BBC NHK 国家地理 Netflix HBO PBS Discovery CCTV 央视`),
};

const COUNTRIES = words(`中国大陆 中国香港 中国台湾 日本 韩国 美国 英国 法国 德国 意大利 西班牙 印度 泰国 俄罗斯 加拿大 澳大利亚
  爱尔兰 瑞典 丹麦 挪威 芬兰 荷兰 比利时 瑞士 奥地利 波兰 捷克 匈牙利 葡萄牙 希腊 冰岛 土耳其 以色列 伊朗 新西兰 新加坡
  马来西亚 越南 菲律宾 印度尼西亚 巴西 墨西哥 阿根廷 南非`);

const BASE_REGIONS = ['华语', '欧美', ...COUNTRIES];
const SPARSE_SHOW_REGIONS = new Set(words('冰岛 伊朗 越南 印度尼西亚'));

const REGIONS: Record<ChannelMode, string[]> = {
  tv: BASE_REGIONS,
  movie: BASE_REGIONS,
  anime: BASE_REGIONS,
  show: BASE_REGIONS.filter((region) => !SPARSE_SHOW_REGIONS.has(region)),
  doc: BASE_REGIONS,
};

const currentYear = new Date().getFullYear();
const YEARS = [
  ...Array.from({ length: Math.max(0, currentYear - 2010 + 1) }, (_, index) =>
    String(currentYear - index)
  ),
  '2000年代',
  '90年代',
  '80年代',
  '70年代',
  '60年代',
  '更早',
];

const FilterRow = ({
  label,
  options,
  value,
  onChange,
}: {
  label: string;
  options: string[];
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

  const limit = label === '地区' ? 9 : 12;
  const shown = isDesktop && !expanded ? options.slice(0, limit) : options;
  const visible =
    value !== '全部' && !shown.includes(value) ? [...shown, value] : shown;
  const canExpand = isDesktop && options.length > limit;

  return (
    <div className='cinema-channel-filter-row' data-expanded={expanded}>
      <span className='cinema-channel-filter-label'>{label}</span>
      <div
        className='cinema-channel-filter-options scrollbar-hide'
        role='group'
        aria-label={label}
      >
        {['全部', ...visible].map((option) => (
          <button
            key={option}
            type='button'
            className='cinema-channel-filter-pill'
            aria-pressed={value === option}
            onClick={() => onChange(option)}
          >
            {option}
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

function DoubanPageClient() {
  const searchParams = useSearchParams();
  const rawType = searchParams.get('type') || 'movie';
  const categoryParam = searchParams.get('category') || '';
  const genreParam = searchParams.get('genre') || '';

  const mode: ChannelMode =
    rawType === 'tv' && categoryParam === 'tv_documentary'
      ? 'doc'
      : rawType === 'movie' || rawType === 'show' || rawType === 'anime'
        ? rawType
        : 'tv';

  const initialGenre =
    mode === 'tv' && genreParam && GENRES.tv.includes(genreParam)
      ? genreParam
      : '全部';

  return <Channel key={JSON.stringify([mode, initialGenre])} mode={mode} initialGenre={initialGenre} />;
}

function Channel({ mode, initialGenre }: { mode: ChannelMode; initialGenre: string }) {
  const [genre, setGenre] = useState(initialGenre);
  const [region, setRegion] = useState('全部');
  const [year, setYear] = useState('全部');
  const [sort, setSort] = useState<SortValue>('U');
  const [items, setItems] = useState<DoubanItem[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadingMore, setLoadingMore] = useState(false);
  const [hasMore, setHasMore] = useState(false);
  const [page, setPage] = useState(0);
  const requestIdRef = useRef(0);

  const [refresh, setRefresh] = useState(0);
  const [failedPage, setFailedPage] = useState<number | null>(null);

  const pageTitle =
    mode === 'movie'
      ? '电影'
      : mode === 'show'
        ? '综艺'
        : mode === 'anime'
          ? '动漫'
          : mode === 'doc'
            ? '纪录片'
            : '电视剧';

  const buildRequests = useCallback(
    (pageIndex: number) => {
      const common = {
        pageLimit: PAGE_SIZE,
        pageStart: pageIndex * PAGE_SIZE,
        region: region === '全部' ? '' : region,
        year: year === '全部' ? '' : year,
        platform: '',
        sort,
      };
      const genreValue = genre === '全部' ? '' : genre;

      if (mode === 'movie') {
        return [{ kind: 'movie' as const, category: genreValue, format: '', label: '', ...common }];
      }

      if (mode === 'show') {
        return [{ kind: 'tv' as const, category: genreValue, format: '综艺', label: '', ...common }];
      }

      if (mode === 'anime') {
        return [
          { kind: 'tv' as const, category: '动画', format: '电视剧', label: genreValue, ...common },
          { kind: 'movie' as const, category: '动画', format: '', label: genreValue, ...common },
        ];
      }

      if (mode === 'doc') {
        return [
          { kind: 'tv' as const, category: '纪录片', format: '电视剧', label: genreValue, ...common },
          { kind: 'movie' as const, category: '纪录片', format: '', label: genreValue, ...common },
        ];
      }

      return [{ kind: 'tv' as const, category: genreValue, format: '电视剧', label: '', ...common }];
    },
    [mode, genre, region, year, sort]
  );

  const fetchPageData = useCallback(
    async (pageIndex: number, onPartial?: (list: DoubanItem[]) => void) => {
      const requests = buildRequests(pageIndex);
      let shown = false;
      const results = await Promise.all(requests.map(async params => {
        const list = await loadList(params);
        if (!shown && requests.length > 1 && list?.length) {
          shown = true;
          onPartial?.(list);
        }
        return list;
      }));
      const lists = results.map(result => result ?? []);
      const seen = new Set<string>();
      const merged: DoubanItem[] = [];
      const maxLength = Math.max(0, ...lists.map((list) => list.length));
      for (let index = 0; index < maxLength; index += 1) {
        lists.forEach((list) => {
          const item = list[index];
          if (item && !seen.has(item.id)) {
            seen.add(item.id);
            merged.push(item);
          }
        });
      }
      const more = lists.some(list => list.length >= PAGE_SIZE);
      return { list: merged, hasMore: more, complete: results.every(list => list !== null) };
    },
    [buildRequests]
  );

  const filterKey = JSON.stringify({ mode, genre, region, year, sort });

  useEffect(() => {
    const requestId = ++requestIdRef.current;
    const cached = firstPages.get(filterKey);
    setFailedPage(null);
    setLoading(!cached);
    setLoadingMore(false);
    setItems(cached?.list ?? []);
    setHasMore(false);
    setPage(0);
    if (cached && Date.now() - cached.timestamp < 300000) {
      setHasMore(cached.hasMore);
      return () => { requestIdRef.current++; };
    }

    void fetchPageData(0, partial => {
      if (requestId !== requestIdRef.current || cached) return;
      setItems(partial);
      setLoading(false);
    }).then(({ list, hasMore: more, complete }) => {
      if (requestId !== requestIdRef.current) return;
      if (!complete) setFailedPage(0);
      if (!complete && cached) {
        setHasMore(cached.hasMore);
        return;
      }
      if (complete && list.length) {
        firstPages.delete(filterKey);
        if (firstPages.size >= 20) firstPages.delete(firstPages.keys().next().value!);
        firstPages.set(filterKey, { list, hasMore: more, timestamp: Date.now() });
      }
      setItems(list);
      setHasMore(more);
      setLoading(false);
    });
    return () => { requestIdRef.current++; };
  }, [filterKey, fetchPageData, refresh]);

  const loadMore = async () => {
    if (loading || loadingMore || !hasMore) return;
    const requestId = requestIdRef.current;
    const nextPage = page + 1;
    setLoadingMore(true);
    try {
      const { list, hasMore: more, complete } = await fetchPageData(nextPage);
      if (requestId !== requestIdRef.current) return;
      setFailedPage(complete ? null : nextPage);
      setItems((previous) => {
        const seen = new Set(previous.map((item) => item.id));
        const incoming = list.filter((item) => {
          if (seen.has(item.id)) return false;
          seen.add(item.id);
          return true;
        });
        return [...previous, ...incoming];
      });
      if (!complete) return;
      setPage(nextPage);
      setHasMore(more);
    } catch {
      if (requestId === requestIdRef.current) setFailedPage(nextPage);
    } finally {
      if (requestId === requestIdRef.current) setLoadingMore(false);
    }
  };

  const cardType = mode === 'movie' ? 'movie' : mode === 'tv' || mode === 'show' ? 'tv' : '';

  return (
    <PageLayout activePath='/douban'>
      <div className='cinema-channel'>
        <header className='cinema-channel-head'>
          <h1 className='cinema-channel-title'>{pageTitle}</h1>
          <div className='cinema-channel-sorts' role='group' aria-label='排序'>
            {SORT_OPTIONS.map((option) => (
              <button
                key={option.value}
                type='button'
                className='cinema-channel-sort'
                aria-pressed={sort === option.value}
                onClick={() => setSort(option.value)}
              >
                {option.label}
              </button>
            ))}
          </div>
        </header>

        <div className='cinema-channel-filters'>
          <FilterRow
            label='类型'
            options={GENRES[mode]}
            value={genre}
            onChange={setGenre}
          />
          <FilterRow
            label='地区'
            options={REGIONS[mode]}
            value={region}
            onChange={setRegion}
          />
          <FilterRow
            label='年份'
            options={YEARS}
            value={year}
            onChange={setYear}
          />
        </div>

        {loading ? (
          <div className='cinema-channel-grid'>
            {Array.from({ length: 18 }).map((_, index) => (
              <DoubanCardSkeleton key={index} />
            ))}
          </div>
        ) : items.length > 0 ? (
          <div className='cinema-channel-grid'>
            {items.map((item) => (
              <div key={item.id} className='w-full min-w-0'>
                <VideoCard
                  from='douban'
                  id={item.id}
                  title={item.title}
                  poster={item.poster}
                  douban_id={Number(item.id)}
                  rate={item.rate}
                  year={item.year}
                  type={cardType}
                />
              </div>
            ))}
          </div>
        ) : (
          <p className='cinema-channel-empty'>{failedPage === 0 ? '加载失败，请重试' : '暂无相关内容'}</p>
        )}

        {!loading && (hasMore || failedPage !== null) && (
          <div className='cinema-channel-more'>
            <button type='button' onClick={() => failedPage === 0 ? setRefresh(value => value + 1) : void loadMore()} disabled={loadingMore}>
              {loadingMore ? '加载中…' : failedPage !== null ? '重新加载' : '加载更多'}
            </button>
          </div>
        )}
      </div>
    </PageLayout>
  );
}

export default function DoubanPage() {
  return (
    <Suspense>
      <DoubanPageClient />
    </Suspense>
  );
}
