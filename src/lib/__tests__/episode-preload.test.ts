import { TextDecoder, TextEncoder } from 'util';

import {
  preloadLevel,
  readyToPreload,
  startEpisodePreload,
  warmNextPlaylist,
} from '../episode-preload';

const video = {
  duration: 1060, currentTime: 930, playbackRate: 2, readyState: 4,
  paused: false, ended: false, seeking: false,
  buffered: { length: 1, start: () => 915, end: () => 946 },
};

it('uses real remaining time, outro and continuous buffer at the current speed', () => {
  expect(readyToPreload(video, -60)).toBe(true);
  expect(readyToPreload(video, 0)).toBe(false);
  expect(readyToPreload({ ...video, playbackRate: 1 }, -60)).toBe(false);
  expect(readyToPreload({ ...video, currentTime: 931 }, -60)).toBe(false);
  expect(readyToPreload({ ...video, currentTime: 992,
    buffered: { length: 1, start: () => 985, end: () => 1000 } }, -60)).toBe(true);
  expect(readyToPreload({ ...video, buffered: { length: 2,
    start: i => i ? 940 : 900, end: i => i ? 1000 : 935 } }, -60)).toBe(false);
  for (const state of ['paused', 'seeking', 'ended']) {
    expect(readyToPreload({ ...video, [state]: true }, -60)).toBe(false);
  }
});

it('does not infer Wi-Fi from a high estimated throughput', () => {
  const connection = new EventTarget();
  expect(preloadLevel(Object.assign(connection, { effectiveType: '4g' }))).toBe('manifest');
  expect(preloadLevel(Object.assign(connection, { type: 'cellular' }))).toBe('off');
  expect(preloadLevel(Object.assign(connection, { type: 'wifi', saveData: true }))).toBe('off');
  expect(preloadLevel(Object.assign(connection, { saveData: false, effectiveType: '3g' }))).toBe('off');
});

const fetchMock = jest.fn();
const url = 'https://video.example/next.m3u8?token=abc';
const playlist = '#EXTM3U\n#EXTINF:5,\n../first.ts?v=2\n#EXTINF:5,\nsecond.ts\n#EXT-X-ENDLIST';
const originalFetch = global.fetch;
const originalDecoder = global.TextDecoder;

function response(text: string, bytes?: number) {
  const reader = {
    cancel: jest.fn(),
    read: jest.fn().mockResolvedValueOnce({ value: new TextEncoder().encode(text) })
      .mockResolvedValue({ done: true }),
  };
  return { ok: true, url: 'https://cdn.example/path/a/index.m3u8',
    headers: { get: () => bytes }, body: { getReader: () => reader }, reader };
}

beforeEach(() => {
  fetchMock.mockReset();
  Object.assign(global, { fetch: fetchMock, TextDecoder });
  Object.defineProperty(navigator, 'connection', {
    configurable: true, value: Object.assign(new EventTarget(), { type: 'wifi' }),
  });
});

afterEach(() => {
  Object.assign(global, { fetch: originalFetch, TextDecoder: originalDecoder });
  Reflect.deleteProperty(navigator, 'connection');
});

it('uses the final manifest URL and reads at most one bounded segment', async () => {
  const large = response('', 3 * 1024 * 1024);
  fetchMock.mockResolvedValueOnce(response(playlist)).mockResolvedValueOnce(large);
  await warmNextPlaylist(url, new AbortController().signal);
  expect(fetchMock).toHaveBeenCalledTimes(2);
  expect(fetchMock.mock.calls[1][0]).toBe('https://cdn.example/path/first.ts?v=2');
  expect(large.reader.cancel).toHaveBeenCalled();
  expect(large.reader.read).not.toHaveBeenCalled();
});

it.each(['#EXT-X-KEY:METHOD=AES-128', '#EXT-X-STREAM-INF:', '#EXT-X-BYTERANGE:9', '#EXT-X-MAP:'])(
  'does not guess segments for %s', async tag => {
    fetchMock.mockResolvedValueOnce(response(playlist.replace('#EXTINF', tag + '\n#EXTINF')));
    await warmNextPlaylist(url, new AbortController().signal);
    expect(fetchMock).toHaveBeenCalledTimes(1);
  }
);

it('skips internal endpoints and aborts active work on stalls', async () => {
  await warmNextPlaylist('/api/proxy.m3u8', new AbortController().signal);
  expect(fetchMock).not.toHaveBeenCalled();
  fetchMock.mockResolvedValueOnce(response(playlist));
  const element = document.createElement('video');
  const task = startEpisodePreload(element, url);
  element.dispatchEvent(new Event('waiting'));
  await task.done;
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0][1].signal.aborted).toBe(true);
});
