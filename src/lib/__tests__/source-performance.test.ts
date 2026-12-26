import { observeSourcePlayback, sourcePreference } from '../source-performance.client';

let mockUser = 'viewer';
jest.mock('../auth', () => ({
  getAuthInfoFromBrowserCookie: () => ({ username: mockUser }),
}));

const source = { source: 'cms1', proxyMode: false };
const network = Object.assign(new EventTarget(), { type: 'wifi' });
const observers: Array<ReturnType<typeof observeSourcePlayback>> = [];

function watch(item = source) {
  const video = document.createElement('video');
  Object.defineProperty(video, 'paused', { value: false });
  const observer = observeSourcePlayback(video, item);
  observers.push(observer);
  const emit = (name: string) => video.dispatchEvent(new Event(name));
  const start = (delay = 700) => {
    jest.advanceTimersByTime(delay);
    emit('playing');
  };
  const advance = () => {
    jest.advanceTimersByTime(8100);
    video.currentTime += 8;
    emit('timeupdate');
  };
  return { emit, start, advance, observer };
}

function stableStart(delay?: number) {
  const sample = watch();
  sample.start(delay);
  sample.advance();
  sample.observer?.stop();
}

beforeEach(() => {
  jest.useFakeTimers('modern');
  mockUser = 'viewer';
  network.type = 'wifi';
  Object.defineProperty(navigator, 'connection', { configurable: true, value: network });
});

afterEach(() => {
  observers.splice(0).forEach(observer => observer?.stop());
  Reflect.deleteProperty(navigator, 'connection');
  history.replaceState({}, '', '/');
  localStorage.clear();
  jest.restoreAllMocks();
  jest.useRealTimers();
});

it('requires two distinct fast starts with actual playback, and expires old evidence', () => {
  stableStart();
  const sample = watch();
  sample.start();
  jest.advanceTimersByTime(9000);
  sample.emit('timeupdate');
  expect(sourcePreference()(source)).toBe(0);
  sample.advance();
  expect(sourcePreference()(source)).toBe(1);
  jest.advanceTimersByTime(30 * 60_000);
  expect(sourcePreference()(source)).toBe(0);
});

it('a slow start removes the shortcut without marking the source unavailable', () => {
  stableStart();
  stableStart();
  stableStart(3400);
  expect(sourcePreference()(source)).toBe(0);
});

it('penalizes a sustained stall only temporarily, ignoring repeated events after a failure', () => {
  stableStart();
  const sample = watch();
  sample.start();
  sample.advance();
  sample.emit('waiting');
  jest.advanceTimersByTime(2499);
  expect(sourcePreference()(source)).toBe(1);
  jest.advanceTimersByTime(1);
  expect(sourcePreference()(source)).toBe(-1);
  jest.advanceTimersByTime(300_000);
  sample.emit('error');
  expect(sourcePreference()(source)).toBe(0);
});

it.each(['pause', 'seeking', 'playing'])('does not count a wait interrupted by %s', event => {
  const sample = watch();
  sample.start();
  sample.emit('waiting');
  jest.advanceTimersByTime(500);
  sample.emit(event);
  jest.advanceTimersByTime(3000);
  expect(sourcePreference()(source)).toBe(0);
});

it('isolates networks, accounts, proxies and special entries', () => {
  stableStart();
  stableStart();
  expect(sourcePreference()({ ...source, proxyMode: true })).toBe(0);
  network.type = 'cellular';
  expect(sourcePreference()(source)).toBe(0);
  network.type = 'wifi';
  mockUser = 'other';
  expect(sourcePreference()(source)).toBe(0);
  mockUser = 'viewer';
  history.replaceState({}, '', '/play?special=1');
  expect(sourcePreference()(source)).toBe(0);
  history.replaceState({}, '', '/play');
  expect(sourcePreference()(source)).toBe(1);
});

it('does not record abandoned sessions, network changes or direct links', () => {
  const sample = watch();
  sample.start();
  network.dispatchEvent(new Event('change'));
  sample.advance();
  sample.observer?.fail();
  watch({ ...source, source: 'directplay' }).observer?.fail();
  watch({ ...source, source: 'https://example.org/stream?token=private' }).observer?.fail();
  const next = watch();
  next.start();
  next.observer?.stop();
  next.advance();
  expect(localStorage.length).toBe(0);
});

it('ignores history with full checks, quality-first preferences or disabled optimization', () => {
  watch().observer?.fail();
  expect(sourcePreference()(source)).toBe(-1);
  for (const [key, value] of [
    ['preferStrategy', 'full'], ['preferMode', 'resolution'], ['enableOptimization', 'false'],
  ]) {
    localStorage.setItem(key, value);
    expect(sourcePreference()(source)).toBe(0);
    localStorage.removeItem(key);
  }
});

it('handles blocked storage and limits the local history size', () => {
  for (let i = 0; i < 60; i++) watch({ ...source, source: 'cms' + i }).observer?.fail();
  expect(JSON.parse(localStorage.getItem(localStorage.key(0)!)!)).toHaveLength(48);
  jest.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('blocked'); });
  expect(sourcePreference()(source)).toBe(0);
  expect(() => stableStart()).not.toThrow();
});
