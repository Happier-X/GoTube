/** @jest-environment node */
import type { NextRequest } from 'next/server';

import type { AdminConfig } from '@/lib/admin.types';
import { getAuthInfoFromCookie } from '@/lib/auth';
import { getConfig, setCachedConfig } from '@/lib/config';
import { readBox } from '@/lib/server/box-http';
import { inspectPhonePlugins } from '@/lib/server/box-plugin';
import { refreshBoxSubscriptions } from '@/lib/server/box-subscription';
import { localBox } from '@/lib/tvbox';
import { activeLiveSources, activeVideoSources } from '@/lib/tvbox-policy';
import { GET as readAdmin, POST as saveAdmin } from '../config/route';
import { POST as changeLive } from '../live/route';
import { POST as changeVideo } from '../source/route';
import { POST } from './route';

jest.mock('next/server', () => ({
  NextResponse: {
    json: (data: unknown, opts?: { status: number }) => ({
      status: opts?.status || 200,
      json: async () => data,
    }),
  },
}));
jest.mock('@/lib/auth', () => ({ getAuthInfoFromCookie: jest.fn() }));
jest.mock('@/lib/live', () => ({
  deleteCachedLiveChannels: jest.fn(),
  refreshLiveChannels: jest.fn(),
}));
jest.mock('@/lib/config', () => ({
  getConfig: jest.fn(),
  setCachedConfig: jest.fn(),
  configSelfCheck: (config: AdminConfig) => config,
}));
jest.mock('@/lib/db', () => ({
  db: {
    saveAdminConfig: jest.fn(),
    deleteGlobalValue: jest.fn(),
    getUserInfoV2: async () => ({ role: 'admin', banned: false }),
  },
}));
jest.mock('@/lib/server/box-plugin', () => ({
  inspectPhonePlugins: jest.fn(async () => ({})),
}));
jest.mock('@/lib/server/box-http', () => ({
  ...jest.requireActual('@/lib/server/box-http'),
  readBox: jest.fn(),
}));
const url = 'https://site.example/box.json';
const data = { url, text: '{sites:[{key:"a", name:"源",api:"./vod",type:1}]}' };
const env = process.env;
let cfg: AdminConfig;
beforeEach(() => {
  process.env = { ...env, USERNAME: 'owner', NEXT_PUBLIC_STORAGE_TYPE: 'd1' };
  jest.clearAllMocks();
  cfg = { SourceConfig: [], LiveConfig: [] } as unknown as AdminConfig;
  (getAuthInfoFromCookie as jest.Mock).mockReturnValue({ username: 'owner' });
  (getConfig as jest.Mock).mockImplementation(async () => cfg);
  (setCachedConfig as jest.Mock).mockImplementation(async (next) => {
    cfg = next;
  });
  (readBox as jest.Mock).mockResolvedValue(data);
});
afterEach(() => {
  process.env = env;
});
async function send(action: string, extra: Record<string, unknown> = {}) {
  return POST({
    headers: { get: () => 'application/json' },
    json: async () => ({ url, action, ...extra }),
  } as unknown as NextRequest);
}
it('does not fetch for non-owners', async () => {
  (getAuthInfoFromCookie as jest.Mock).mockReturnValue({ username: 'admin' });
  expect((await send('preview')).status).toBe(403);
  expect((await send('inspect')).status).toBe(403);
  expect(inspectPhonePlugins).not.toHaveBeenCalled();
  expect((await send('preview', { url: localBox })).status).toBe(403);
  expect(readBox).not.toHaveBeenCalled();
  expect((await send('policy', { only: false })).status).toBe(403);
  expect(setCachedConfig).not.toHaveBeenCalled();
});

it('migrates existing entries without contacting a subscription and restores the original sources', async () => {
  const video = {
    key: 'old-vod',
    name: '旧点播',
    api: 'https://site.example/vod/',
    from: 'config' as const,
    weight: 85,
    proxyMode: true,
    disabled: true,
  };
  const live = {
    key: 'old-tv',
    name: '旧直播',
    url: 'https://site.example/iptv',
    epg: 'https://site.example/epg',
    ua: 'tv',
    from: 'custom' as const,
  };
  cfg.SourceConfig = [
    video,
    { ...video, key: 'ignored', api: 'https://site.example/other' },
  ];
  cfg.LiveConfig = [live];
  cfg.SpecialSourceApis = [video.key];
  cfg.ClientAdSourceApis = [video.key];
  const initial = JSON.parse(JSON.stringify(cfg));
  const local = { url: localBox };
  const { rows, version } = await (await send('preview', local)).json();
  const keys = [rows[0].key, rows[2].key];
  expect(rows[0].reuse).toEqual({
    key: video.key,
    name: video.name,
    disabled: true,
  });
  expect(
    (await send('import', { ...local, version, keys, auto: true })).status
  ).toBe(200);
  expect(cfg.SourceConfig).toHaveLength(2);
  expect(cfg.SourceConfig[0]).toMatchObject({ ...video, tvboxKey: keys[0] });
  expect(cfg.LiveConfig?.[0]).toMatchObject({ ...live, tvboxKey: keys[1] });
  expect(cfg.TVBoxSubscriptions?.[0]).toMatchObject({
    keys: [video.key, live.key],
    auto: false,
  });
  expect((await send('toggle', { ...local, auto: true })).status).toBe(400);
  expect((await send('refresh', local)).status).toBe(400);
  expect(activeVideoSources(cfg)).toEqual([]);
  expect(activeLiveSources(cfg)).toHaveLength(1);
  expect((await send('remove', local)).status).toBe(200);
  expect(activeLiveSources(cfg)).toHaveLength(0);
  expect(cfg).toEqual({ ...initial, TVBoxSubscriptions: [] });
  expect(readBox).not.toHaveBeenCalled();
});

it('requires a fresh preview and refuses ambiguous, private and incompatible migrations', async () => {
  const base = {
    name: 'old',
    api: 'https://site.example/first',
    from: 'custom' as const,
  };
  cfg.SourceConfig = [
    { ...base, key: 'a' },
    { ...base, key: 'b' },
    { ...base, key: 'private', api: 'http://127.0.0.1/x' },
    {
      ...base,
      key: 'detail',
      api: 'https://site.example/special',
      detail: 'https://detail.example',
    },
    { ...base, key: 'ok', api: 'https://site.example/other' },
  ];
  const { rows, version } = await (
    await send('preview', { url: localBox })
  ).json();
  for (const row of rows.slice(0, 3)) {
    expect(row.reason).toBeTruthy();
    expect(
      (await send('import', { url: localBox, version, keys: [row.key] })).status
    ).toBe(400);
  }
  expect(
    (await send('import', { url: localBox, version, keys: [rows[3].key] }))
      .status
  ).toBe(200);
  cfg.SourceConfig[4].api = 'https://different.example/other';
  expect(
    (await send('import', { url: localBox, version, keys: [rows[4].key] }))
      .status
  ).toBe(400);
  expect(readBox).not.toHaveBeenCalled();
  expect(setCachedConfig).toHaveBeenCalledTimes(1);
});

it('links a remote row by address, updates only its approved key and rejects takeover by another subscription', async () => {
  cfg.SourceConfig = [
    {
      key: 'stable',
      name: '本地名称',
      api: 'https://site.example/vod/',
      weight: 90,
      from: 'custom',
    },
  ];
  const { rows, version } = await (await send('preview')).json();
  const keys = [rows[0].key];
  expect(rows[0].reuse.key).toBe('stable');
  expect((await send('import', { version, keys, auto: true })).status).toBe(
    200
  );
  expect(cfg.TVBoxSubscriptions?.[0].keys).toEqual(['stable']);
  const other = await (
    await send('preview', { url: 'https://site.example/other' })
  ).json();
  expect(other.rows[0].reason).toContain('其他订阅');
  (readBox as jest.Mock).mockResolvedValueOnce({
    ...data,
    text: data.text.replace('./vod', './new'),
  });
  expect((await send('refresh')).status).toBe(200);
  expect(cfg.SourceConfig).toEqual([
    {
      key: 'stable',
      name: '本地名称',
      api: 'https://site.example/new',
      tvboxKey: keys[0],
      weight: 90,
      from: 'custom',
    },
  ]);
  (readBox as jest.Mock).mockResolvedValueOnce({
    ...data,
    text: data.text.replace('./vod', 'https://other.example/vod'),
  });
  expect((await send('refresh')).status).toBe(400);
  expect(cfg.SourceConfig[0].api).toBe('https://site.example/new');
  expect((await send('remove')).status).toBe(200);
  expect(cfg.SourceConfig[0].tvboxKey).toBeUndefined();
});

it('never allows a stale client to enable legacy sources', async () => {
  const before = JSON.stringify(cfg);
  expect((await send('policy', { only: false })).status).toBe(400);
  expect(JSON.stringify(cfg)).toBe(before);
});

it('binds an approved JAR to Android only and revokes it on unsubscribe', async () => {
  (readBox as jest.Mock).mockResolvedValue({
    url,
    text: JSON.stringify({
      spider: './example.jar',
      sites: [{ api: 'csp_Example', name: '示例' }],
    }),
  });
  const jar = 'https://site.example/example.jar';
  jest
    .mocked(inspectPhonePlugins)
    .mockResolvedValueOnce({ [jar]: { sha256: 'a'.repeat(64) } });
  const { rows, version, inspections } = await (await send('preview')).json();
  expect(inspections[jar].sha256).toBe('a'.repeat(64));
  const keys = [rows[0].key];
  expect(
    (await send('inspect', { rowKey: keys[0], version: 'stale' })).status
  ).toBe(400);
  expect((await send('import', { keys, version })).status).toBe(400);
  expect((await send('check', { keys, version })).status).toBe(400);
  const pins = { [rows[0].phone.jar]: { sha256: 'a'.repeat(64), hosts: [] } };
  expect((await send('import', { keys, version, pins })).status).toBe(200);
  expect(inspectPhonePlugins).toHaveBeenCalledTimes(1);
  expect(cfg.TVBoxSubscriptions?.[0].android?.[keys[0]]?.spider).toBe(
    'Example'
  );
  expect(cfg.SourceConfig).toHaveLength(1);
  expect((await send('remove')).status).toBe(200);
  expect(cfg.SourceConfig).toHaveLength(0);
  expect(cfg.TVBoxSubscriptions).toHaveLength(0);
});
it('gives admins membership without subscription credentials and ignores stale general settings', async () => {
  const { rows, version } = await (await send('preview')).json();
  const keys = [rows[0].key];
  await send('import', { keys, version });
  (getAuthInfoFromCookie as jest.Mock).mockReturnValue({ username: 'admin' });
  const request = {
    json: async () => ({
      SourceConfig: [],
      TVBoxOnly: false,
      TVBoxSubscriptions: [],
    }),
  } as unknown as NextRequest;
  const admin = await (await readAdmin(request)).json();
  expect(admin.TVBoxKeys).toEqual(keys);
  expect(admin.Config.TVBoxSubscriptions).toBeUndefined();
  expect(JSON.stringify(admin)).not.toContain(url);
  expect((await saveAdmin(request)).status).toBe(200);
  expect(cfg.SourceConfig[0].key).toBe(keys[0]);
  expect(cfg).not.toHaveProperty('TVBoxOnly');
  expect(cfg.TVBoxSubscriptions?.[0].url).toBe(url);
});
it('protects imported addresses from old direct editing and batch deletion', async () => {
  (readBox as jest.Mock).mockResolvedValue({
    ...data,
    text: '{sites:[{api:"./vod"}], lives:[{name:"TV",url:"./tv.m3u"}]}',
  });
  const { rows, version } = await (await send('preview')).json();
  const keys = rows.map((row: { key: string }) => row.key);
  expect((await send('import', { keys, version })).status).toBe(200);
  const request = (action: string, key: string) =>
    ({
      json: async () => ({
        action,
        key,
        keys: [key],
        name: 'Other',
        api: 'https://other.example',
        url: 'https://other.example',
      }),
    } as unknown as NextRequest);
  expect((await changeVideo(request('update', keys[0]))).status).toBe(409);
  expect((await changeLive(request('edit', keys[1]))).status).toBe(409);
  expect((await changeVideo(request('add', 'other'))).status).toBe(409);
  expect((await changeLive(request('add', 'other'))).status).toBe(409);
  expect((await changeVideo(request('batch_enable', 'other'))).status).toBe(
    409
  );
  expect((await changeLive(request('enable', 'other'))).status).toBe(409);
  expect((await changeVideo(request('batch_delete', keys[0]))).status).toBe(
    409
  );
  expect(cfg.SourceConfig[0].key).toEqual(keys[0]);
  expect((await changeLive(request('disable', keys[1]))).status).toBe(200);
  expect(cfg.LiveConfig?.[0].disabled).toBe(true);
});
it('rejects preview changes before writing', async () => {
  const { rows, version } = await (await send('preview')).json();
  (readBox as jest.Mock).mockResolvedValueOnce({
    ...data,
    text: data.text.replace('vod', 'changed'),
  });
  expect((await send('import', { version, keys: [rows[0].key] })).status).toBe(
    400
  );
  expect(setCachedConfig).not.toHaveBeenCalled();
});
it('respects refresh intervals, keeps working sources after failure and detaches cleanly', async () => {
  const { rows, version } = await (await send('preview')).json();
  expect(
    (await send('import', { version, keys: [rows[0].key], auto: true })).status
  ).toBe(200);
  expect(cfg.SourceConfig).toHaveLength(1);
  await refreshBoxSubscriptions();
  expect(readBox).toHaveBeenCalledTimes(2);
  cfg.TVBoxSubscriptions![0].checked = '2021-01-01';
  (readBox as jest.Mock).mockRejectedValueOnce(new Error('offline'));
  await refreshBoxSubscriptions();
  expect(cfg.TVBoxSubscriptions![0].problem).toBeTruthy();
  expect(cfg.SourceConfig[0].api).toEqual('https://site.example/vod');
  await send('toggle', { auto: false });
  expect(cfg.TVBoxSubscriptions![0].auto).toBe(false);
  await send('remove');
  expect(cfg.TVBoxSubscriptions).toEqual([]);
  expect(cfg.SourceConfig).toHaveLength(1);
});
