import { act, renderHook } from '@testing-library/react';

import { useSourceProbes } from '@/hooks/useSourceProbes';
import { episodeProbeUrl, probeTimeoutMs, runSourceProbes } from '@/lib/source-probe';
import { getVideoResolutionFromM3u8 } from '@/lib/utils';

jest.mock('@/lib/utils', () => ({ getVideoResolutionFromM3u8: jest.fn() }));

const sources = Array.from({ length: 7 }, (_, index) => ({
  source: 'cms', id: String(index), title: '节目', year: '2026',
  episodes: [`https://example.org/${index}/1.m3u8`, `https://example.org/${index}/2.m3u8`],
  source_name: '片源', poster: '', episodes_titles: [],
}));
const info = { quality: '720p', loadSpeed: '1 MB/s', bitrate: '3 Mbps', pingTime: 50 };
const probe = getVideoResolutionFromM3u8 as jest.Mock;

afterEach(() => {
  probe.mockReset();
  localStorage.clear();
  jest.useRealTimers();
});

it('probes the requested episode and respects proxy routing and the timeout setting', () => {
  const proxied = { ...sources[0], proxyMode: true };
  expect(episodeProbeUrl(proxied, 2)).toBeNull();
  const url = new URL(episodeProbeUrl(proxied, 1)!, location.href);
  expect(url.pathname).toBe('/api/proxy/vod/m3u8');
  expect(url.searchParams.get('url')).toBe(proxied.episodes[1]);
  expect(probeTimeoutMs()).toBe(4000);
  localStorage.setItem('speedTestTimeout', '10000');
  expect(probeTimeoutMs()).toBe(10000);
});

it('starts two candidates together and aborts a straggler after a fast success', async () => {
  jest.useFakeTimers();
  const slow = jest.fn();
  const test = jest.fn((item, signal) => {
    if (item.id === '1') return Promise.resolve(item.id);
    signal.addEventListener('abort', slow);
    return new Promise<string>(() => undefined);
  });
  const result = runSourceProbes(sources.slice(0, 2), 'fast', 4000, new AbortController().signal, test);
  expect(test).toHaveBeenCalledTimes(2);
  await act(async () => { await Promise.resolve(); });
  jest.advanceTimersByTime(249);
  expect(slow).not.toHaveBeenCalled();
  jest.advanceTimersByTime(1);
  expect(await result).toEqual(['1']);
  expect(slow).toHaveBeenCalledTimes(1);
});

it('bounds quick mode even if every probe stalls, and stops immediately on navigation', async () => {
  jest.useFakeTimers();
  const stalled = jest.fn(() => new Promise<string>(() => undefined));
  const controller = new AbortController();
  const result = runSourceProbes(sources, 'fast', 4000, controller.signal, stalled);
  expect(stalled).toHaveBeenCalledTimes(3);
  jest.advanceTimersByTime(4000);
  expect(await result).toEqual([]);
  const full = runSourceProbes(sources, 'full', 4000, controller.signal, stalled);
  controller.abort();
  expect(await full).toEqual([]);
});

it('still tests all candidates in full mode, with bounded concurrency and isolated errors', async () => {
  let running = 0;
  let peak = 0;
  const result = await runSourceProbes(sources, 'full', 4000, new AbortController().signal,
    async source => {
      peak = Math.max(peak, ++running);
      await Promise.resolve();
      running--;
      if (source.id === '1') throw new Error('unavailable');
      return source.id;
    });
  expect(peak).toBe(4);
  expect(result).toEqual(['0', '2', '3', '4', '5', '6']);
});

it('shares panel slots across batches, skips preset results, and ignores cancelled completions', async () => {
  const finish: Array<(value: typeof info) => void> = [];
  probe.mockImplementation(() => new Promise(resolve => finish.push(resolve)));
  const preset = new Map([['cms-0', info]]);
  const { result, rerender } = renderHook(
    ({ open, size, index }) => useSourceProbes(open, true, index, sources.slice(0, size), index ? undefined : preset),
    { initialProps: { open: true, size: 3, index: 0 } }
  );
  expect(probe).toHaveBeenCalledTimes(2);
  rerender({ open: true, size: 7, index: 0 });
  expect(probe).toHaveBeenCalledTimes(3);
  await act(async () => { finish[0](info); });
  expect(probe).toHaveBeenCalledTimes(4);
  expect(probe.mock.calls[3][0]).toBe(sources[4].episodes[0]);
  rerender({ open: false, size: 7, index: 0 });
  expect(probe.mock.calls.slice(1).every(([, , signal]) => signal.aborted)).toBe(true);
  rerender({ open: true, size: 7, index: 1 });
  expect(probe.mock.calls[4][0]).toBe(sources[0].episodes[1]);
  await act(async () => { finish[1](info); });
  expect(result.current.videoInfoMap.size).toBe(0);
});

it('supports manual retesting when automatic testing is off', async () => {
  probe.mockResolvedValue(info);
  const { result } = renderHook(() => useSourceProbes(true, false, 0, sources.slice(0, 2)));
  expect(probe).not.toHaveBeenCalled();
  await act(async () => { result.current.retestAllSources(); });
  expect(probe).toHaveBeenCalledTimes(2);
  expect(result.current.isRetestingAll).toBe(false);
  await act(async () => { result.current.retestSource(sources[0]); });
  expect(probe).toHaveBeenCalledTimes(3);
});
