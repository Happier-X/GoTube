/** @jest-environment node */
import { ReadableStream } from 'stream/web';
import type { NextRequest } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { validRequest } from '@/lib/server/dongpian';
import { GET, POST as configure } from '../admin/dongpian/route';
import { POST } from './route';

jest.mock('@/lib/auth', () => ({ getAuthInfoFromCookie: jest.fn() }));
let mockStored: string | null = null;
jest.mock('@/lib/db', () => ({
  db: {
    getGlobalValue: async () => mockStored,
    setGlobalValue: async (_: string, v: string) => {
      mockStored = v;
    },
    deleteGlobalValue: async () => {
      mockStored = null;
    },
  },
}));

const original = global.fetch;
const env = process.env;
const upstream = jest.fn();
jest.mock('next/server', () => ({
  NextResponse: {
    json: (data: unknown, options: { status: number }) => ({
      status: options.status,
      json: async () => data,
    }),
  },
}));
function response(data: object, { status = 200 } = {}) {
  return {
    ok: status === 200,
    status,
    body: new ReadableStream({
      start(c) {
        c.enqueue(Buffer.from(JSON.stringify(data)));
        c.close();
      },
    }),
  };
}
function request(input: object = {}) {
  return {
    ...response(input),
    headers: { get: () => 'application/json' },
  } as unknown as NextRequest;
}
const user = (username: string) =>
  (getAuthInfoFromCookie as jest.Mock).mockReturnValue({ username });
beforeEach(() => {
  process.env = {
    ...env,
    USERNAME: 'owner',
    PASSWORD: 'test-only',
    NEXT_PUBLIC_STORAGE_TYPE: 'redis',
  };
  mockStored = null;
  global.fetch = upstream.mockReset();
  user('owner');
});
afterEach(() => {
  global.fetch = original;
  process.env = env;
});

test('owner validates once, members can search and resolve lines until removed', async () => {
  upstream.mockImplementation(async () => response({ sections: [] }));
  const save = await configure(
    request({ action: 'save', key: 'test-credential' })
  );
  expect(await save.json()).toEqual({ configured: true });
  expect(mockStored).toBeTruthy();
  expect(mockStored).not.toContain('test-credential');
  expect(await (await GET(request())).json()).toEqual({ configured: true });
  const before = mockStored;
  upstream.mockResolvedValueOnce(
    response({ error: 'rejected' }, { status: 401 })
  );
  expect(
    (await configure(request({ action: 'save', key: 'bad' }))).status
  ).toBe(422);
  expect(mockStored).toBe(before);
  user('member');
  expect((await configure(request({ action: 'remove' }))).status).toBe(403);
  expect((await GET(request())).status).toBe(403);
  const path =
    'browse/catalog?limit=24&page=1&q=%E5%BF%83&query_mode=fast_v3&search_fields=all';
  expect((await POST(request({ path, body: null }))).status).toBe(200);
  const [url, options] = upstream.mock.calls[2];
  expect(String(url)).toBe('https://www.dongpian.ai/v1/' + path);
  expect(options.headers['X-AI-Movie-Signature']).toMatch(/^[a-f0-9]{64}$/);
  expect(options.headers.Authorization).toBeUndefined();
  expect(options.redirect).toBe('error');
  const body = { ticket: 'synthetic' };
  await POST(request({ path: 'playback/resolve-line?view=compact', body }));
  expect(upstream.mock.calls[3][1]).toMatchObject({
    method: 'POST',
    body: JSON.stringify(body),
  });
  upstream.mockResolvedValueOnce(response({}, { status: 401 }));
  expect((await POST(request({ path }))).status).toBe(424);
  user('owner');
  expect(await (await configure(request({ action: 'remove' }))).json()).toEqual(
    { configured: false }
  );
  expect((await POST(request({ path }))).status).toBe(404);
});

test('rejects unauthenticated, unrelated and malformed operations before fetch', async () => {
  for (const path of [
    'https://example.org',
    'catalog/../detail',
    'catalog/%2f/detail',
    'account',
    'watch-calendar?extra=true',
    'playback/resolve-line?view=compact',
  ]) {
    expect((await POST(request({ path }))).status).toBe(400);
  }
  expect(validRequest('watch-calendar', { ticket: 'secret' })).toBe(false);
  (getAuthInfoFromCookie as jest.Mock).mockReturnValue(null);
  expect((await POST(request({ path: 'watch-calendar' }))).status).toBe(401);
  expect(upstream).not.toHaveBeenCalled();
});
test.each([
  'feed/home?cards=12&cursor=a%2Bb&mode=page&scope=public&sections=6',
  'short-drama/feed?limit=24&sort=latest',
  'browse/catalog?kind=series&limit=24&page=2',
  'catalog/12/detail',
  'catalog/12/episodes?fallback=default&limit=48&offset=0',
  'playback/resolve/episode-4?view=compact',
  'danmuku/episodes/12/source',
  'watch-calendar',
])('allows native %s', (path) => expect(validRequest(path, null)).toBe(true));
