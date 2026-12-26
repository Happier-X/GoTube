import { act, render, screen } from '@testing-library/react';
import type { ReactNode } from 'react';

import { getPlaybackSources } from '@/lib/playback-search.client';
import { observeSourcePlayback } from '@/lib/source-performance.client';

import DetailPage from '../detail/page';

const mockParams = new URLSearchParams('douban_id=123&title=片名&year=2025');
jest.mock('next/navigation', () => ({ useSearchParams: () => mockParams }));
jest.mock('next/link', () => ({ href, children }: { href: string; children: ReactNode }) =>
  <a href={href}>{children}</a>);
jest.mock('@/lib/auth', () => ({ getAuthInfoFromBrowserCookie: () => ({ username: 'viewer' }) }));
jest.mock('@/lib/db.client', () => ({
  getPlayRecord: async () => null,
  isFavorited: async () => false,
}));
jest.mock('@/lib/tmdb.client', () => ({}));
jest.mock('@/components/PageLayout', () => ({ children }: { children: ReactNode }) => <>{children}</>);
jest.mock('@/components/ProxyImage', () => () => null);
jest.mock('@/components/VideoCard', () => () => null);

const original = global.fetch;
const fetchMock = jest.fn();
beforeEach(() => { global.fetch = fetchMock.mockReset(); });
afterEach(() => {
  global.fetch = original;
  sessionStorage.clear();
  localStorage.clear();
  jest.useRealTimers();
});

it.each([
  { episodes: ['a', 'b'], expected: 'fast' },
  { episodes: ['a'], expected: 'default' },
  { episodes: ['', 'b'], expected: 'default' },
])('considers recent playback only when the candidate covers the available episodes ($episodes)', async ({ episodes, expected }) => {
  jest.useFakeTimers('modern');
  for (let i = 0; i < 2; i++) {
    const video = document.createElement('video');
    Object.defineProperty(video, 'paused', { value: false });
    const observer = observeSourcePlayback(video, { source: 'fast' });
    video.dispatchEvent(new Event('playing'));
    jest.advanceTimersByTime(8100);
    video.currentTime = 8;
    video.dispatchEvent(new Event('timeupdate'));
    observer?.stop();
  }
  const meta = { title: '片名', year: '2025' };
  fetchMock.mockImplementation(async (url: string) => ({
    ok: true,
    json: async () => url.includes('/api/search') ? { results: [
      { ...meta, source: 'default', id: '1', weight: 10, episodes: ['a', 'b'] },
      { ...meta, source: 'fast', id: '2', weight: 1, episodes },
    ] } : meta,
  }));
  await act(async () => { render(<DetailPage />); });
  expect(screen.getByRole('link', { name: '2' }).getAttribute('href')).toContain('source=' + expected);
});

it('starts the source request before metadata resolves, then ranks by the confirmed year', async () => {
  let finish!: () => void;
  const item = { title: '片名', id: 'id', source: 'cms', episodes: ['first', 'second'] };
  fetchMock.mockImplementation((url: string) => {
    if (url.includes('/douban/detail')) return new Promise(resolve => {
      finish = () => resolve({ ok: true, json: async () => ({ title: '片名', year: '2026' }) });
    });
    if (url.includes('/api/search')) return Promise.resolve({
      ok: true, json: async () => ({ results: [
        { ...item, year: '2025' }, { ...item, source: 'matched', year: '2026' },
      ] }),
    });
    return Promise.resolve({ ok: false });
  });
  render(<DetailPage />);
  expect(fetchMock).toHaveBeenCalledTimes(2);
  await act(async () => { finish(); });
  const link = screen.getByRole('link', { name: '2' }).getAttribute('href') || '';
  const params = new URL(link, location.href).searchParams;
  expect(params.get('source')).toBe('matched');
  expect(params.get('episode')).toBe('2');
  await getPlaybackSources(params.get('stitle') || '');
  expect(fetchMock.mock.calls.filter(([url]) => url.includes('/api/search'))).toHaveLength(1);
});

it('cancels page-only metadata on exit and lets the player take over the search', async () => {
  let signal!: AbortSignal;
  let finish!: () => void;
  fetchMock.mockImplementation((url: string, options: RequestInit) => {
    if (url.includes('/douban/detail')) {
      signal = options.signal as AbortSignal;
      return new Promise((_, reject) => signal.addEventListener('abort', () => reject(new Error('left'))));
    }
    return new Promise(resolve => {
      finish = () => resolve({ ok: true, json: async () => ({ results: [{ source: 'cms' }] }) });
    });
  });
  const { unmount } = render(<DetailPage />);
  unmount();
  expect(signal.aborted).toBe(true);
  const player = getPlaybackSources('片名');
  finish();
  expect(await player).toEqual([{ source: 'cms' }]);
  expect(fetchMock).toHaveBeenCalledTimes(2);
});

it('displays a playable exact match while slower sources are still outstanding', async () => {
  const originalSource = global.EventSource;
  const stream = { close: jest.fn(), onmessage: jest.fn() };
  global.EventSource = jest.fn(() => stream) as unknown as typeof EventSource;
  const emit = (type: string, year: string) => stream.onmessage({
    data: JSON.stringify({ type, results: [
      { source: 'vod', id: year, title: '片名', year, episodes: ['one', 'two'] },
    ] }),
  });
  try {
    fetchMock.mockResolvedValue({ ok: true, json: async () => ({ title: '片名', year: '2026' }) });
    await act(async () => { render(<DetailPage />); });
    act(() => emit('source_result', '2024'));
    expect(screen.queryByRole('link', { name: '2' })).toBeNull();
    act(() => emit('source_result', '2026'));
    const second = await screen.findByRole('link', { name: '2' });
    expect(second.getAttribute('href')).toContain('id=2026');
    expect(stream.close).not.toHaveBeenCalled();
    await act(async () => emit('complete', ''));
    expect(stream.close).toHaveBeenCalledTimes(1);
  } finally {
    global.EventSource = originalSource;
  }
});
