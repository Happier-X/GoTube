/** @jest-environment node */
import type { NextRequest } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites } from '@/lib/config';

import { GET } from './route';

jest.mock('next/server', () => ({
  NextResponse: {
    json: (body: unknown, init: { headers: Record<string, string> }) => ({
      headers: { get: (key: string) => init.headers[key] },
      json: () => JSON.parse(JSON.stringify(body)),
    }),
  },
}));

jest.mock('@/lib/auth', () => ({
  getAuthInfoFromCookie: jest.fn(),
  verifySignature: jest.fn(async () => true),
}));
jest.mock('@/lib/config', () => ({
  getConfig: async () => ({
    SiteConfig: {},
    SpecialSourceApis: ['hidden'],
    CustomCategories: [
      { name: '剧', type: 'tv', query: '剧', extra: true },
      { name: 'disabled', disabled: true },
    ],
    SourceConfig: [],
  }),
  getAvailableApiSites: jest.fn(async () => [
    { key: 'public', api: 'https://a.example/api.php/provide/vod' },
    { key: 'private', api: 'https://b.example/api.php/provide/vod?token=test' },
  ]),
}));
jest.mock('@/lib/permissions', () => ({
  getUserFeatureAccess: async () => ({}),
}));
jest.mock('@/lib/source-script', () => ({
  listEnabledSourceScripts: async () => [],
}));

const original = process.env;
beforeEach(() => {
  jest.clearAllMocks();
  process.env = {
    ...original,
    PASSWORD: 'test',
    NEXT_PUBLIC_STORAGE_TYPE: 'd1',
  };
  (getAuthInfoFromCookie as jest.Mock).mockReturnValue({
    username: 'viewer',
    role: 'user',
    signature: 'test',
    timestamp: Date.now(),
    tokenId: 'test',
    refreshToken: 'test',
    refreshExpires: Date.now() + 60000,
  });
});
afterEach(() => {
  process.env = original;
});

async function config(query: string) {
  const url = 'https://site.example/api/server-config' + query;
  const res = await GET({ url, nextUrl: new URL(url) } as NextRequest);
  expect(res.headers.get('Cache-Control')).toBe('private, no-store');
  return res.json();
}

it('keeps mobile source data out of public and regular responses', async () => {
  expect((await config('')).Mobile).toBeUndefined();
  (getAuthInfoFromCookie as jest.Mock).mockReturnValueOnce(null);
  expect((await config('?mobile=1&direct=1')).Mobile).toBeUndefined();
  expect(getAvailableApiSites).not.toHaveBeenCalled();
});

it('omits the plan when device direct access is disabled', async () => {
  const { Mobile } = await config('?mobile=1');
  expect(Mobile.Special).toEqual(['hidden']);
  expect(Mobile.Categories).toEqual([{ name: '剧', type: 'tv', query: '剧' }]);
  expect(Mobile.Plan).toBeUndefined();
  expect(getAvailableApiSites).not.toHaveBeenCalled();
});

it('includes only safe endpoints available to this account', async () => {
  const { Mobile } = await config('?mobile=1&direct=1');
  expect(getAvailableApiSites).toHaveBeenCalledWith('viewer', false, false);
  expect(Mobile.Plan.server).toBe(true);
  expect(Mobile.Plan.sources.map((s: { key: string }) => s.key)).toEqual([
    'public',
  ]);
  expect(JSON.stringify(Mobile)).not.toContain('token=');
});
