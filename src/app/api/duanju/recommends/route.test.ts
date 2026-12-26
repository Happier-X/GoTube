/** @jest-environment node */
import { getAvailableApiSites } from '@/lib/config';
import { readBox } from '@/lib/server/box-http';
import { GET } from './route';

jest.mock('@/lib/auth', () => ({
  getAuthInfoFromCookie: () => ({ username: 'member' }),
}));
jest.mock('@/lib/server/box-config', () => ({
  kindOf: (site: { key: string }) => (site.key === 'plugin' ? 't4' : 'cms'),
  runtimeEndpoint: () => '',
}));
const read = () => GET({} as Parameters<typeof GET>[0]);

jest.mock('next/server', () => ({
  NextResponse: {
    json: (data: unknown, opts?: { headers?: Record<string, string> }) => ({
      headers: { get: (name: string) => opts?.headers?.[name] },
      json: async () => data,
    }),
  },
}));

jest.mock('@/lib/config', () => ({
  getAvailableApiSites: jest.fn(),
}));
jest.mock('@/lib/server/box-http', () => ({
  readBox: jest.fn(),
  publicHttp: (s: string) => s || '',
}));

it('rechecks source membership and address before reusing cached recommendations', async () => {
  const env = process.env;
  process.env = { ...env, NEXT_PUBLIC_STORAGE_TYPE: 'd1' };
  const source = {
    key: 'legacy',
    name: '短剧',
    api: 'https://old.test/api?token=fixture',
  };
  const moved = { ...source, api: 'https://new.test/api?token=fixture' };
  const sites = jest.mocked(getAvailableApiSites);
  sites.mockResolvedValue([source]);
  const request = readBox as jest.Mock;
  request.mockImplementation(async (url: string) => {
    expect(new URL(url).searchParams.get('token')).toBe('fixture');
    const data =
      new URL(url).searchParams.get('ac') === 'list'
        ? { class: [{ type_id: 1, type_name: '短剧' }] }
        : {
            list: [
              {
                vod_id: 1,
                vod_name: new URL(String(url)).hostname,
                vod_play_url: '正片$https://media.test/video.m3u8',
              },
            ],
          };
    return { text: JSON.stringify(data) };
  });
  try {
    const first = await read();
    expect(first.headers.get('Cache-Control')).toBe('private, no-store');
    expect((await first.json()).data[0].title).toBe('old.test');
    await read();
    expect(request).toHaveBeenCalledTimes(2);

    sites.mockResolvedValue([]);
    expect((await (await read()).json()).data).toEqual([]);
    sites.mockResolvedValue([moved]);
    expect((await (await read()).json()).data[0].title).toBe('new.test');
    expect(request).toHaveBeenCalledTimes(4);
  } finally {
    process.env = env;
    request.mockReset();
  }
});

it('includes TVBox T4 dramas with detail-only cards and child categories', async () => {
  const source = {
    key: 'plugin',
    name: 'T4',
    api: 'https://plugin.example/t4',
  };
  jest.mocked(getAvailableApiSites).mockResolvedValue([source]);
  const request = readBox as jest.Mock;
  request.mockImplementation(async (url: string) => {
    const type = new URL(url).searchParams.get('t');
    return {
      text: JSON.stringify(
        !type
          ? {
              class: [
                { type_id: '1', type_name: '微短剧' },
                { type_id: '2', type_pid: '1', type_name: '都市' },
              ],
            }
          : {
              list:
                type === '2' ? [{ vod_id: 'abc', vod_name: '测试短剧' }] : [],
            }
      ),
    };
  });
  expect((await (await read()).json()).data).toEqual([
    expect.objectContaining({ source: 'plugin', id: 'abc', episodes: [] }),
  ]);
  expect(request).toHaveBeenCalledTimes(3);
  request.mockReset();
});
