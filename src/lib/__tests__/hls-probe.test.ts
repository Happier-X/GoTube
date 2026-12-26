import { getVideoResolutionFromM3u8 } from '../utils';

const mockLoad = jest.fn();
const mockDestroy = jest.fn();
const mockAttach = jest.fn();
const mockEvents = new Map<string, (event: string, data: unknown) => void>();

jest.mock('hls.js', () => ({
  __esModule: true,
  default: class {
    static Events: Record<string, string> = {
      MANIFEST_LOADED: 'manifest', FRAG_LOADING: 'loading',
      FRAG_LOADED: 'fragment', ERROR: 'error',
    };
    on = (name: string, handler: (event: string, data: unknown) => void) =>
      mockEvents.set(name, handler);
    loadSource = mockLoad;
    attachMedia = mockAttach;
    destroy = mockDestroy;
  },
}));

const originalFetch = global.fetch;
let attached: Promise<HTMLVideoElement>;
beforeEach(() => {
  jest.useFakeTimers();
  global.fetch = jest.fn();
  attached = new Promise(resolve => mockAttach.mockImplementationOnce(resolve));
});
afterEach(() => {
  global.fetch = originalFetch;
  mockEvents.clear();
  jest.clearAllMocks();
  jest.useRealTimers();
});

it('uses real manifest timings without an extra HEAD and ignores initialization segments', async () => {
  const url = 'https://video.example/file.m3u8?part=a%2Bb';
  const result = getVideoResolutionFromM3u8(url);
  const video = await attached;
  expect(mockLoad).toHaveBeenCalledWith(url);
  expect(global.fetch).not.toHaveBeenCalled();
  mockEvents.get('manifest')!('', { stats: { loading: { first: 88, start: 25 } } });
  video.dispatchEvent(new Event('loadedmetadata'));
  jest.advanceTimersByTime(10);
  mockEvents.get('loading')!('', {});
  jest.advanceTimersByTime(50);
  mockEvents.get('fragment')!('', { frag: { sn: 'initSegment' }, payload: new Uint8Array(40) });
  expect(mockDestroy).not.toHaveBeenCalled();
  mockEvents.get('loading')!('', {});
  jest.advanceTimersByTime(100);
  mockEvents.get('fragment')!('', { frag: { sn: 0, duration: 5 }, payload: new Uint8Array(102400) });
  expect(await result).toMatchObject({ pingTime: 63, loadSpeed: '1000.0 KB/s' });
  expect(mockDestroy).toHaveBeenCalledTimes(1);
  expect(jest.getTimerCount()).toBe(0);
});

it('tears down the probe on abort and never reports the cancellation as a dead source', async () => {
  const controller = new AbortController();
  const result = getVideoResolutionFromM3u8('https://video.example/1.m3u8', 4000, controller.signal);
  await attached;
  controller.abort();
  await expect(result).rejects.toMatchObject({ name: 'AbortError' });
  jest.advanceTimersByTime(4000);
  expect(mockDestroy).toHaveBeenCalledTimes(1);
  expect(jest.getTimerCount()).toBe(0);
});
