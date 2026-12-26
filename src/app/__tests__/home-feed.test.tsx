import { act, fireEvent, render, screen } from '@testing-library/react';
import type { ReactNode } from 'react';

import { getDoubanCategories, getDoubanRecommends } from '@/lib/douban.client';
import type { DoubanResult } from '@/lib/types';

import DoubanPage from '../douban/page';
import Home from '../page';

let mockChannel = 'anime';

jest.mock('next/navigation', () => ({
  useSearchParams: () => new URLSearchParams('type=' + mockChannel),
}));
jest.mock('@/lib/douban.client', () => ({
  getDoubanCategories: jest.fn(),
  getDoubanRecommends: jest.fn(),
}));
jest.mock('@/lib/tmdb.client', () => ({
  getTMDBImageUrl: (path: string) => path,
  getGenreNames: () => [],
}));
jest.mock('@/components/SiteProvider', () => ({
  useSite: () => ({ siteName: 'GoTube' }),
}));
jest.mock(
  '@/components/PageLayout',
  () =>
    ({ children }: { children: ReactNode }) =>
      children
);
jest.mock('@/components/FireworksCanvas', () => () => null);
jest.mock('@/components/HttpWarningDialog', () => () => null);
jest.mock(
  '@/components/CinemaHero',
  () =>
    ({ feature }: { feature?: unknown }) =>
      <span data-testid='feature'>{JSON.stringify(feature)}</span>
);
jest.mock('@/components/VideoCard', () => ({ title }: { title: string }) => (
  <span>{title}</span>
));
jest.mock(
  '@/components/ShortDramaCard',
  () =>
    ({ item }: { item: { title: string } }) =>
      <span>{item.title}</span>
);

const originalFetch = global.fetch;
const originalMatch = window.matchMedia;

beforeEach(() => {
  mockChannel = 'anime';
  localStorage.clear();
  window.matchMedia = jest.fn().mockReturnValue({
    matches: true,
    addEventListener: jest.fn(),
    removeEventListener: jest.fn(),
  });
  jest.mocked(getDoubanCategories).mockImplementation(async ({ type }) => ({
    code: 200,
    message: '',
    list: [{ title: type, id: type, year: '', poster: '', rate: '' }],
  }));
});

it('动漫频道先显示较快的列表，另一批返回后合并，重进复用首屏', async () => {
  const result = (id: string): DoubanResult => ({
    code: 200,
    message: '',
    list: [{ id, title: '动画' + id, year: '', rate: '', poster: '' }],
  });
  let finish!: (value: DoubanResult) => void;
  const slow = new Promise<DoubanResult>((resolve) => {
    finish = resolve;
  });
  jest
    .mocked(getDoubanRecommends)
    .mockResolvedValueOnce(result('1'))
    .mockReturnValueOnce(slow);
  const view = render(<DoubanPage />);
  await screen.findByText('动画1');
  expect(screen.queryByText('动画2')).toBeNull();
  await act(async () => {
    finish(result('2'));
  });
  await screen.findByText('动画2');
  view.unmount();
  render(<DoubanPage />);
  await screen.findByText('动画2');
  expect(getDoubanRecommends).toHaveBeenCalledTimes(2);
});

afterEach(() => {
  global.fetch = originalFetch;
  window.matchMedia = originalMatch;
  jest.clearAllMocks();
});

it('短剧仍在等待时先显示已返回的分类，返回首页复用缓存', async () => {
  let finish!: (response: Response) => void;
  const slow = new Promise<Response>((resolve) => {
    finish = resolve;
  });
  global.fetch = jest.fn(async (url) =>
    String(url).includes('short-drama') ? slow : ({ ok: false } as Response)
  );
  const first = render(<Home />);
  await screen.findByText('tv');
  expect(screen.queryByText('短剧示例')).toBeNull();
  await act(async () => {
    finish({
      ok: true,
      json: async () => ({
        code: 200,
        data: { items: [{ id: '1', title: '短剧示例' }] },
      }),
    } as Response);
  });
  await screen.findByText('短剧示例');
  first.unmount();
  render(<Home />);
  await screen.findByText('短剧示例');
  expect(getDoubanCategories).toHaveBeenCalledTimes(5);
  expect(
    jest
      .mocked(fetch)
      .mock.calls.filter(([url]) => String(url).includes('short-drama'))
  ).toHaveLength(1);
});

it('只有电影过期时只重拉电影，刷新失败仍显示已有内容', async () => {
  for (const key of [
    'movies',
    'tvshows',
    'variety',
    'anime',
    'documentary',
    'short_drama_v2',
  ]) {
    localStorage.setItem(
      'homepage_' + key,
      JSON.stringify({
        timestamp: key === 'movies' ? 0 : Date.now(),
        data: [{ title: key, id: '1' }],
      })
    );
  }
  global.fetch = jest.fn().mockResolvedValue({ ok: false });
  jest.mocked(getDoubanCategories).mockRejectedValueOnce(new Error('offline'));
  render(<Home />);
  await screen.findByText('movies');
  expect(getDoubanCategories).toHaveBeenCalledTimes(1);
  expect(getDoubanCategories).toHaveBeenCalledWith(
    expect.objectContaining({ kind: 'movie' })
  );
});

it('频道加载下一页失败时保留已有影片，重试不跳页、不重复', async () => {
  const result = (start: number, count: number): DoubanResult => ({
    code: 200,
    message: '',
    list: Array.from({ length: count }, (_, i) => ({
      id: String(start + i),
      title: '影片' + (start + i),
      year: '',
      poster: '',
      rate: '',
    })),
  });
  mockChannel = 'tv&category=tv_documentary';
  const fetchPage = jest.mocked(getDoubanRecommends);
  fetchPage
    .mockResolvedValueOnce(result(0, 25))
    .mockResolvedValueOnce(result(25, 1))
    .mockRejectedValueOnce(new Error('offline'))
    .mockResolvedValueOnce(result(26, 1))
    .mockResolvedValueOnce(result(27, 1))
    .mockResolvedValueOnce(result(26, 1));
  render(<DoubanPage />);
  fireEvent.click(await screen.findByText('加载更多'));
  const retry = await screen.findByText('重新加载');
  expect(screen.getByText('影片0')).toBeTruthy();
  expect(screen.getByText('影片26')).toBeTruthy();
  fireEvent.click(retry);
  await screen.findByText('影片27');
  expect(screen.getAllByText('影片26')).toHaveLength(1);
  expect(
    fetchPage.mock.calls.slice(-4).map(([params]) => params.pageStart)
  ).toEqual([25, 25, 25, 25]);
});

it.each(['Douban', 'TX', 'TMDB'])(
  '横幅只使用 %s 实际提供的影片编号',
  async (source) => {
    global.fetch = jest.fn(async (url) =>
      String(url).includes('trending')
        ? ({
            ok: true,
            json: async () => ({
              code: 200,
              source,
              list: [
                {
                  id: 123,
                  title: '横幅影片',
                  backdrop_path: 'wide',
                  poster_path: source === 'TX' ? 'wide' : 'poster',
                },
              ],
            }),
          } as Response)
        : ({ ok: false } as Response)
    );
    render(<Home />);
    const hero = await screen.findByText(/横幅影片/);
    const feature = JSON.parse(hero.textContent || '{}');
    expect(feature.doubanId).toBe(source === 'Douban' ? 123 : undefined);
    expect(feature.tmdbId).toBe(source === 'TMDB' ? 123 : undefined);
  }
);
