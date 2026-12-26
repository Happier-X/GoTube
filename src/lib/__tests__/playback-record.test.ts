import { resolveEpisodeStart, saveLocalEpisodeProgress } from '../episode-progress';

let mockUsername = 'alice';
jest.mock('../auth', () => ({
  getAuthInfoFromBrowserCookie: () => ({ username: mockUsername }),
}));

const originalFetch = global.fetch;
const fetchMock = jest.fn();
const record = { index: 4, play_time: 92, save_time: 100 };
const remote = (key: string) => ({ ok: true, json: async () => ({ [key]: record }) });

beforeEach(() => {
  jest.resetModules();
  mockUsername = 'alice';
  global.fetch = fetchMock.mockReset();
  Object.assign(window, { RUNTIME_CONFIG: { STORAGE_TYPE: 'redis', SPECIAL_SOURCE_APIS: ['hidden'] } });
});

afterEach(() => {
  localStorage.clear();
  history.replaceState({}, '', '/');
  Reflect.deleteProperty(window, 'RUNTIME_CONFIG');
  global.fetch = originalFetch;
});

it('honors explicit selection, resumes a matching episode and uses newer local progress', () => {
  expect(resolveEpisodeStart('show', 9, 2, record)).toEqual({ index: 2, time: null });
  expect(resolveEpisodeStart('show', 9, null, record)).toEqual({ index: 3, time: 92 });
  expect(resolveEpisodeStart('show', 2, 8, record)).toEqual({ index: 0, time: null });
  saveLocalEpisodeProgress('show', 3, 29, 300);
  expect(resolveEpisodeStart('show', 9, 3, record)).toEqual({ index: 3, time: 29 });
});

it('shares reads across detail and player without replacing the full history', async () => {
  const { getPlayRecord, getCachedPlayRecordsSnapshot } = await import('../db.client');
  fetchMock.mockResolvedValue(remote('vod+id+2'));
  const read = () => getPlayRecord('vod', 'id+2');
  expect(await Promise.all([read(), read()])).toEqual([record, record]);
  expect(await read()).toEqual(record);
  expect(fetchMock).toHaveBeenCalledTimes(1);
  expect(fetchMock.mock.calls[0][0]).toBe('/api/playrecords?key=vod%2Bid%2B2');
  expect(getCachedPlayRecordsSnapshot()).toEqual({});
  mockUsername = 'bob';
  fetchMock.mockResolvedValue({ ok: true, json: async () => ({}) });
  expect(await read()).toBeNull();
  expect(fetchMock).toHaveBeenCalledTimes(2);
});

it('discards in-flight results after account changes and respects special sources', async () => {
  const { getPlayRecord } = await import('../db.client');
  fetchMock.mockResolvedValue(remote('hidden+id'));
  expect(await getPlayRecord('hidden', 'id')).toBeNull();
  expect(fetchMock).not.toHaveBeenCalled();
  history.replaceState({}, '', '/play?special=1');
  const pending = getPlayRecord('hidden', 'id');
  mockUsername = 'bob';
  expect(await pending).toBeNull();
  expect(await getPlayRecord('hidden', 'id')).toEqual(record);
  expect(await getPlayRecord('vod', 'id')).toBeNull();
});

it('keeps optimistic progress when a delayed request returns', async () => {
  const { getPlayRecord, savePlayRecord } = await import('../db.client');
  fetchMock.mockResolvedValue(remote('vod+id'));
  const pending = getPlayRecord('vod', 'id');
  const latest = { ...record, title: 'show', source_name: 'vod', year: '', cover: '',
    total_time: 300, total_episodes: 10, save_time: Date.now(), play_time: 112 };
  await savePlayRecord('vod', 'id', latest);
  expect(await pending).toEqual(latest);
  expect(await getPlayRecord('vod', 'id')).toEqual(latest);
});

it('falls back to an existing record when remote synchronization is slow', async () => {
  const { getPlayRecord, savePlayRecord } = await import('../db.client');
  const saved = { ...record, title: 'show', source_name: 'vod', year: '', cover: '',
    total_time: 300, total_episodes: 10, save_time: Date.now() - 60000 };
  fetchMock.mockResolvedValueOnce({ ok: true });
  await savePlayRecord('vod', 'id', saved);
  jest.useFakeTimers();
  try {
    fetchMock.mockImplementationOnce((_, { signal }) => new Promise((_, reject) => {
      signal.addEventListener('abort', () => reject(new Error('cancelled')));
    }));
    const pending = getPlayRecord('vod', 'id');
    jest.advanceTimersByTime(1200);
    expect(await pending).toEqual(saved);
  } finally {
    jest.useRealTimers();
  }
});

it('uses local-only history without a network request', async () => {
  Object.assign(window, { RUNTIME_CONFIG: { STORAGE_TYPE: 'localstorage' } });
  localStorage.setItem('moontv_play_records', JSON.stringify({ 'vod+id': record }));
  const { getPlayRecord } = await import('../db.client');
  expect(await getPlayRecord('vod', 'id')).toEqual(record);
  expect(fetchMock).not.toHaveBeenCalled();
});
