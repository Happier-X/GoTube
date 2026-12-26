/** @jest-environment node */
import type { NextRequest } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { db } from '@/lib/db';

import { GET } from './route';

jest.mock('next/server', () => ({
  NextResponse: {
    json: (
      body: unknown,
      init: { status?: number; headers?: Record<string, string> }
    ) => ({
      status: init.status ?? 200,
      headers: { get: (key: string) => init.headers?.[key] },
      json: () => body,
    }),
  },
}));
jest.mock('@/lib/auth', () => ({ getAuthInfoFromCookie: jest.fn() }));
jest.mock('@/lib/db', () => ({
  db: {
    getUserInfoV2: jest.fn(async () => ({ playrecord_migrated: true })),
    getPlayRecord: jest.fn(async () => ({ index: 2 })),
    getAllPlayRecords: jest.fn(async () => ({ 'vod+1': { index: 4 } })),
    migratePlayRecords: jest.fn(),
  },
}));

const request = (query: string) =>
  GET({ url: 'https://site.example/api/playrecords' + query } as NextRequest);

beforeEach(() => {
  jest.clearAllMocks();
  (getAuthInfoFromCookie as jest.Mock).mockReturnValue({ username: 'viewer' });
});

it('looks up a single scoped key after migration without loading the library', async () => {
  (db.getUserInfoV2 as jest.Mock).mockResolvedValueOnce({
    playrecord_migrated: false,
  });
  const response = await request('?key=vod%2B2%2B3');
  expect(db.migratePlayRecords).toHaveBeenCalledWith('viewer');
  expect(db.getPlayRecord).toHaveBeenCalledWith('viewer', 'vod', '2+3');
  expect(db.getAllPlayRecords).not.toHaveBeenCalled();
  expect(response.headers.get('Cache-Control')).toBe('private, no-store');
  expect(await response.json()).toEqual({ 'vod+2+3': { index: 2 } });
});

it('does not expand missing or invalid keys to full history', async () => {
  (db.getPlayRecord as jest.Mock).mockResolvedValueOnce(null);
  expect(await (await request('?key=vod%2B9')).json()).toEqual({});
  for (const key of ['', 'bad', 'vod%2B', '%2B2']) {
    expect((await request('?key=' + key)).status).toBe(400);
  }
  expect(db.getAllPlayRecords).not.toHaveBeenCalled();
});

it('keeps the full history endpoint and enforces login and account status', async () => {
  expect(await (await request('')).json()).toEqual({ 'vod+1': { index: 4 } });
  (getAuthInfoFromCookie as jest.Mock).mockReturnValueOnce(null);
  expect((await request('?key=vod%2B1')).status).toBe(401);
  (db.getUserInfoV2 as jest.Mock).mockResolvedValueOnce({ banned: true });
  expect((await request('?key=vod%2B1')).status).toBe(401);
  expect(db.getPlayRecord).not.toHaveBeenCalled();
});
