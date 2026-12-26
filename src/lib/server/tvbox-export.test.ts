/** @jest-environment node */

import { NextRequest } from 'next/server';

import { GET as catalog } from '@/app/api/tvbox/catalog/route';
import { GET as subscribe } from '@/app/api/tvbox/subscribe/route';
import { getAvailableApiSites } from '@/lib/config';
import { db } from '@/lib/db';

import { boxQuery } from './box-vod';

jest.mock('next/server', () => {
  const { runInThisContext } =
    jest.requireActual<typeof import('node:vm')>('node:vm');
  Object.assign(
    global,
    runInThisContext('({ Request, Response, Headers, fetch })')
  );
  return jest.requireActual('next/server');
});
jest.mock('@/lib/config', () => ({
  getConfig: async () => ({ LiveConfig: [] }),
  getAvailableApiSites: jest.fn(),
}));
jest.mock('@/lib/db', () => ({
  db: { getUsernameByTvboxToken: jest.fn(), getUserInfoV2: jest.fn() },
}));
jest.mock('@/lib/live', () => ({}));
jest.mock('@/lib/permissions', () => ({
  hasFeaturePermission: async () => false,
}));
jest.mock('./box-vod', () => ({ boxQuery: jest.fn() }));

const site = {
  key: 'retained',
  tvboxKey: 'tb_cms_0123456789abcdefabcd',
  name: 'TVBox',
  api: 'https://vod.example/api?token=server',
};
const env = process.env;
const endpoint = 'https://tv.example/api/tvbox/';
beforeEach(() => {
  process.env = {
    ...env,
    ENABLE_TVBOX_SUBSCRIBE: 'true',
    TVBOX_SUBSCRIBE_TOKEN: 'owner',
    TVBOX_BLOCKED_SOURCES: 'blocked',
    SITE_BASE: '',
  };
  jest.clearAllMocks();
  (db.getUsernameByTvboxToken as jest.Mock).mockImplementation(async (token) =>
    token === 'viewer' ? 'alice' : null
  );
  (db.getUserInfoV2 as jest.Mock).mockResolvedValue({ banned: false });
  (getAvailableApiSites as jest.Mock).mockResolvedValue([
    site,
    { ...site, key: 'blocked' },
    { key: 'old', api: site.api },
  ]);
});
afterEach(() => {
  process.env = env;
});
it('exports filtered TVBox catalogs by authorized key and never forwards credentials', async () => {
  const sub = await subscribe(
    new NextRequest(
      endpoint +
        'subscribe?token=viewer&adFilter=true&origin=https://other.example'
    )
  );
  const { sites } = await sub.json();
  expect(sites).toHaveLength(1);
  expect(getAvailableApiSites).toHaveBeenCalledWith('alice');
  expect(sites[0].api).toMatch(/^https:\/\/tv\.example\/api\/tvbox\/catalog\?/);
  expect(sites[0].api).not.toContain('server');
  const media = 'https://cdn.example/a.m3u8?key=123';
  (boxQuery as jest.Mock).mockResolvedValue(
    JSON.stringify({
      list: [{ vod_play_from: 'line', vod_play_url: '正片$' + media }],
    })
  );
  const url = sites[0].api + '&ac=videolist&pg=2&custom=ignore';
  const data = await (await catalog(new NextRequest(url))).json();
  expect(boxQuery).toHaveBeenCalledWith(
    site,
    { ac: 'videolist', pg: '2' },
    15000
  );
  const playback = new URL(data.list[0].vod_play_url.split('$')[1]);
  expect(playback.searchParams.get('url')).toBe(media);
  expect(playback.searchParams.get('source')).toBe(site.key);
  (getAvailableApiSites as jest.Mock).mockResolvedValue([]);
  expect((await catalog(new NextRequest(url))).status).toBe(403);
  expect(boxQuery).toHaveBeenCalledTimes(1);
});
it('denies arbitrary targets, missing credentials, blocked sites and banned viewers', async () => {
  const request = (query: string) =>
    catalog(new NextRequest(endpoint + 'catalog?' + query));
  expect((await request('api=https://vod.example&token=owner')).status).toBe(
    400
  );
  expect((await request('source=retained')).status).toBe(401);
  expect((await request('source=blocked&token=owner')).status).toBe(403);
  expect((await request('source=old&token=owner')).status).toBe(403);
  (db.getUserInfoV2 as jest.Mock).mockResolvedValue({ banned: true });
  expect((await request('source=retained&token=viewer')).status).toBe(403);
  expect(boxQuery).not.toHaveBeenCalled();
});
