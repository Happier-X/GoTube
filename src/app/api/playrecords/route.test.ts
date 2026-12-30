/** @jest-environment node */
import type { NextRequest } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { db } from '@/lib/db';

import { DELETE, GET, POST } from './route';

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
    savePlayRecord: jest.fn(),
    deletePlayRecord: jest.fn(),
    deletePlayRecords: jest.fn(),
    storage: { cleanupOldPlayRecords: jest.fn(async () => undefined) },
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

const remove = (query: string, text = '') =>
  DELETE({
    url: 'https://site.example/api/playrecords' + query,
    text: async () => text,
  } as NextRequest);

it('preserves the entire video ID on save and delete', async () => {
  const record = { title: '心诉', source_name: 'a', index: 2, save_time: 1 };
  const response = await POST({
    json: async () => ({ key: 'vod+a+b', record }),
  } as NextRequest);
  expect(response.status).toBe(200);
  expect(db.savePlayRecord).toHaveBeenCalledWith(
    'viewer',
    'vod',
    'a+b',
    record
  );
  expect((await remove('?key=vod%2Ba%2Bb')).status).toBe(200);
  expect(db.deletePlayRecord).toHaveBeenCalledWith('viewer', 'vod', 'a+b');
});

it('never clears account history on an empty or malformed selection', async () => {
  for (const body of [
    '',
    '{}',
    '{"keys":[]}',
    '{"keys":["a+1",null]}',
    '{"keys":["bad"]}',
  ]) {
    expect((await remove('', body)).status).toBe(400);
  }
  expect((await remove('?key=')).status).toBe(400);
  expect(db.getAllPlayRecords).not.toHaveBeenCalled();
  expect(db.deletePlayRecord).not.toHaveBeenCalled();
  expect(db.deletePlayRecords).not.toHaveBeenCalled();
  expect(
    (await remove('', JSON.stringify({ keys: ['a+1', 'a+1', 'b+2+3'] }))).status
  ).toBe(200);
  expect(db.deletePlayRecords).toHaveBeenCalledWith('viewer', ['a+1', 'b+2+3']);
});
