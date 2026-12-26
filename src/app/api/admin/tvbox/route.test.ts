/** @jest-environment node */
import type { NextRequest } from 'next/server';

import type { AdminConfig } from '@/lib/admin.types';
import { getAuthInfoFromCookie } from '@/lib/auth';
import { getConfig, setCachedConfig } from '@/lib/config';
import { readBox } from '@/lib/server/box-http';
import { refreshBoxSubscriptions } from '@/lib/server/box-subscription';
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
jest.mock('@/lib/config', () => ({
  getConfig: jest.fn(),
  setCachedConfig: jest.fn(),
}));
jest.mock('@/lib/db', () => ({ db: { saveAdminConfig: jest.fn() } }));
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
  expect(readBox).not.toHaveBeenCalled();
});
it('binds an approved JAR to Android only and revokes it on unsubscribe', async () => {
  (readBox as jest.Mock).mockResolvedValue({
    url,
    text: JSON.stringify({
      spider: './example.jar',
      sites: [{ api: 'csp_Example', name: '示例' }],
    }),
  });
  const { rows, version } = await (await send('preview')).json();
  const keys = [rows[0].key];
  expect((await send('import', { keys, version })).status).toBe(400);
  expect((await send('check', { keys, version })).status).toBe(400);
  const pins = { [rows[0].phone.jar]: { sha256: 'a'.repeat(64), hosts: [] } };
  expect((await send('import', { keys, version, pins })).status).toBe(200);
  expect(cfg.TVBoxSubscriptions?.[0].android?.[keys[0]]?.spider).toBe(
    'Example'
  );
  expect(cfg.SourceConfig).toHaveLength(1);
  expect((await send('remove')).status).toBe(200);
  expect(cfg.SourceConfig).toHaveLength(0);
  expect(cfg.TVBoxSubscriptions).toHaveLength(0);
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
