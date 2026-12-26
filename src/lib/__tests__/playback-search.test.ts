import { getFreshEpisodeDetail } from '../episode-detail.client';
import {
  clearSearchCache,
  firstPlayableSources,
  getPlaybackSources,
  readSearchCache,
  writeSearchCache,
} from '../playback-search.client';
import { fetchTVAlternates, fetchTVDetail } from '@/components/tv/player/utils';

let mockUser = 'first';
jest.mock('../auth', () => ({
  getAuthInfoFromBrowserCookie: () => ({ username: mockUser }),
}));

const item = {
  source: 'cms', id: 'a+b', title: '测试', poster: '', source_name: '测试源',
  year: '2026', episodes: ['1.m3u8'], episodes_titles: ['第一集'],
};
const other = { ...item, source: 'second' };
const fetchMock = jest.fn();
const original = global.fetch;
const ok = (data: unknown) => ({ ok: true, json: async () => data });

beforeEach(() => {
  global.fetch = fetchMock.mockReset();
  mockUser = 'first';
});

afterEach(() => {
  sessionStorage.clear();
  global.fetch = original;
  jest.restoreAllMocks();
});

it('coalesces an in-flight lookup and reuses complete results for less than a minute', async () => {
  const clock = jest.spyOn(Date, 'now').mockReturnValue(100000);
  fetchMock.mockResolvedValue(ok({ results: [item] }));
  const pending = getPlaybackSources(' 测试 ');
  const player = getPlaybackSources('测试');
  expect(await Promise.all([pending, player])).toEqual([[item], [item]]);
  clock.mockReturnValue(159999);
  expect(await getPlaybackSources('测试')).toEqual([item]);
  expect(fetchMock).toHaveBeenCalledTimes(1);
  clock.mockReturnValue(160000);
  fetchMock.mockResolvedValue(ok({ results: [item, other] }));
  expect(await getPlaybackSources('测试')).toEqual([item, other]);
  expect(fetchMock).toHaveBeenCalledTimes(2);
});

it('keeps partial results for preview only, and retries failed and empty searches', async () => {
  writeSearchCache('测试', [item], 'partial');
  fetchMock.mockRejectedValueOnce(new Error('timeout'))
    .mockResolvedValueOnce(ok({ results: [] }))
    .mockResolvedValueOnce(ok({ results: [other] }));
  await expect(getPlaybackSources('测试')).rejects.toThrow('timeout');
  expect(await getPlaybackSources('测试')).toEqual([]);
  expect(await getPlaybackSources('测试')).toEqual([other]);
  expect(readSearchCache('测试')?.status).toBe('complete');
});

it('isolates accounts, entry types and delayed responses', async () => {
  writeSearchCache('测试', [item], 'complete', true);
  writeSearchCache('测试_special', [other]);
  expect(readSearchCache('测试')).toBeNull();
  fetchMock.mockResolvedValue(ok({ results: [item] }));
  const pending = getPlaybackSources('测试');
  mockUser = 'second';
  expect(await pending).toEqual([]);
  expect(readSearchCache('测试', true)).toBeNull();
  expect(readSearchCache('测试')).toBeNull();
  await getPlaybackSources('测试', true);
  expect(fetchMock.mock.calls[1][0]).toContain('special=1');
});

it('does not repopulate a cleared snapshot from a superseded request', async () => {
  fetchMock.mockResolvedValue(ok({ results: [item] }));
  const pending = getPlaybackSources('测试');
  clearSearchCache('测试');
  writeSearchCache('测试', [other]);
  await pending;
  expect(readSearchCache('测试')?.results).toEqual([other]);
});

it('gets a TV episode without waiting for alternate sources or searching during probes', async () => {
  fetchMock.mockResolvedValueOnce(ok(item)).mockResolvedValueOnce(ok({ results: [other, item] }));
  const result = await fetchTVDetail(item);
  expect(result.sources).toEqual([item]);
  expect(await getFreshEpisodeDetail(item.source, item.id)).toEqual(item);
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0][0]).toContain('id=a%2Bb');
  expect(await fetchTVAlternates(result.detail)).toEqual([item, other]);
  expect(fetchMock).toHaveBeenCalledTimes(2);
  mockUser = 'second';
  fetchMock.mockResolvedValueOnce(ok({ ...item, episodes: ['updated'] }));
  expect((await getFreshEpisodeDetail(item.source, item.id)).episodes).toEqual(['updated']);
});

describe('progressive source search', () => {
  const originalSource = global.EventSource;
  let stream: {
    close: jest.Mock;
    onmessage: (event: { data: string }) => void;
    onerror: () => void;
  };
  const send = (type: string, results = [item]) =>
    stream.onmessage({ data: JSON.stringify({ type, results }) });

  beforeEach(() => {
    jest.useFakeTimers();
    stream = { close: jest.fn(), onmessage: jest.fn(), onerror: jest.fn() };
    global.EventSource = jest.fn(() => stream) as unknown as typeof EventSource;
  });

  afterEach(() => {
    global.EventSource = originalSource;
    localStorage.removeItem('fluidSearch');
    jest.useRealTimers();
  });

  it('shares the live stream, replays the first batch and deduplicates later results', async () => {
    const progress = jest.fn();
    const detail = getPlaybackSources('测试', true, { onProgress: progress });
    send('source_result');
    expect(progress).toHaveBeenCalledWith([item]);
    expect(readSearchCache('测试', true)).toBeNull();
    const playerProgress = jest.fn();
    const player = getPlaybackSources('测试', true, { onProgress: playerProgress });
    expect(playerProgress).toHaveBeenCalledWith([item]);
    expect(global.EventSource).toHaveBeenCalledTimes(1);
    expect(global.EventSource).toHaveBeenCalledWith(expect.stringContaining('special=1'));
    send('source_error');
    send('source_result', [item, other]);
    jest.advanceTimersByTime(100);
    expect(playerProgress).toHaveBeenLastCalledWith([item, other]);
    send('complete');
    expect(await detail).toEqual([item, other]);
    expect(await player).toEqual([item, other]);
    expect(readSearchCache('测试', true)?.status).toBe('complete');
    expect(stream.close).toHaveBeenCalledTimes(1);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('keeps interrupted results partial and never fans out again on a late disconnect', async () => {
    const pending = getPlaybackSources('测试', false, { onProgress: jest.fn() });
    send('source_result');
    stream.onerror();
    expect(await pending).toEqual([item]);
    expect(readSearchCache('测试')?.status).toBe('partial');
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it('falls back once if a stream cannot open and honors the disabled setting', async () => {
    fetchMock.mockResolvedValue(ok({ results: [item] }));
    const pending = getPlaybackSources('测试', false, { onProgress: jest.fn() });
    stream.onerror();
    stream.onerror();
    expect(await pending).toEqual([item]);
    expect(fetchMock).toHaveBeenCalledTimes(1);
    localStorage.setItem('fluidSearch', 'false');
    await getPlaybackSources('另一部', false, { onProgress: jest.fn() });
    expect(global.EventSource).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it('closes a stalled stream and releases the request for a new search', async () => {
    const pending = getPlaybackSources('测试', false, { onProgress: jest.fn() });
    jest.advanceTimersByTime(25000);
    await expect(pending).rejects.toThrow('超时');
    expect(stream.close).toHaveBeenCalledTimes(1);
    fetchMock.mockResolvedValue(ok({ results: [item] }));
    expect(await getPlaybackSources('测试')).toEqual([item]);
  });

  it('starts with eligible episodes before slow sources finish, keeping a short comparison window', async () => {
    const next = { ...item, episodes: ['first', 'second'] };
    let progress!: (items: typeof item[]) => void;
    const selected = firstPlayableSources(listener => {
      progress = listener;
      return new Promise(() => undefined);
    }, '2026', 1, true);
    const result = jest.fn();
    void selected.then(result);
    progress([item, { ...next, year: '2025' }, { ...next, source: 'tb_t4_0123456789abcdefabcd' }]);
    jest.advanceTimersByTime(2000);
    await Promise.resolve();
    expect(result).not.toHaveBeenCalled();
    progress([next]);
    jest.advanceTimersByTime(249);
    progress([next, { ...next, source: 'second' }]);
    expect(await selected).toHaveLength(2);
    expect(jest.getTimerCount()).toBe(0);
  });
});
