/** @jest-environment node */
import { ReadableStream, Response } from 'next/dist/compiled/@edge-runtime/primitives';
import type { NextRequest } from 'next/server';

import { getAvailableApiSites } from '@/lib/config';
import { searchFromApi } from '@/lib/downstream';

import { GET } from './route';

// Jest 27 的 Node 环境没有 Fetch 全局对象，测试使用 Next 自带的 Web Streams。
Object.assign(global, { ReadableStream, Response });
jest.mock('next/server', () => ({ NextResponse: {} }));
jest.mock('@/lib/auth', () => ({ getAuthInfoFromCookie: () => ({ username: 'viewer' }) }));
jest.mock('@/lib/config', () => ({
  getAvailableApiSites: jest.fn(),
  getConfig: async () => ({ SourceConfig: [], SiteConfig: {} }),
}));
jest.mock('@/lib/downstream', () => ({ searchFromApi: jest.fn() }));
jest.mock('@/lib/server/search-plan', () => ({
  remoteSearch: (sites: unknown[]) => ({ sites, scripts: false }),
  searchDeadline: (request: Promise<unknown>) => request,
}));
jest.mock('@/lib/source-script', () => ({}));
jest.mock('@/lib/server/search-scripts', () => ({}));
jest.mock('@/lib/yellow', () => ({ yellowWords: ['excluded'] }));

const request = () => GET({ url: 'https://site.example/api/search/ws?q=series' } as NextRequest);

it('sends filtered results before the last provider settles, then reports one final count', async () => {
  let finish!: () => void;
  (getAvailableApiSites as jest.Mock).mockResolvedValue([{ key: 'slow' }, { key: 'fast' }]);
  (searchFromApi as jest.Mock)
    .mockImplementationOnce(() => new Promise(resolve => {
      finish = () => resolve([{ source: 'slow' }]);
    }))
    .mockResolvedValueOnce([{ source: 'fast' }, { source: 'fast', type_name: 'excluded' }]);
  const response = await request();
  expect(response.headers.get('cache-control')).toContain('no-transform');
  const reader = response.body!.getReader();
  const next = async () => {
    const chunk = await reader.read();
    return JSON.parse(new TextDecoder().decode(chunk.value).slice(6));
  };
  expect(await next()).toMatchObject({ type: 'start', totalSources: 2 });
  const first = await next();
  expect(first).toMatchObject({ type: 'source_result', source: 'fast' });
  expect(first.results).toHaveLength(1);
  finish();
  expect(await next()).toMatchObject({ type: 'source_result', source: 'slow' });
  expect(await next()).toMatchObject({ type: 'complete', totalResults: 2, completedSources: 2 });
  expect((await reader.read()).done).toBe(true);
});

it('terminates immediately when the account has no enabled sources', async () => {
  (getAvailableApiSites as jest.Mock).mockResolvedValue([]);
  const body = await (await request()).text();
  expect(body).toContain('"type":"complete"');
  expect(body).toContain('"totalResults":0');
});
