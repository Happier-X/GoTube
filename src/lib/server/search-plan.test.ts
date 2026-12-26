import type { AdminConfig } from '@/lib/admin.types';
import { executeSavedSourceScript } from '@/lib/source-script';
import { mobileSources, remoteSearch } from './search-plan';
import { searchScript } from './search-scripts';

jest.mock('@/lib/source-script', () => ({
  executeSavedSourceScript: jest.fn(async () => ({ result: [] })),
  normalizeScriptSources: () => [{ id: 'one', name: 'One' }],
  normalizeScriptSearchResults: () => [],
}));
const standard = {
  key: 'plain',
  name: 'public',
  api: 'https://vod.example/api.php/provide/vod/',
};
const sites = [
  standard,
  { ...standard, key: 'secret', api: standard.api + '?key=sensitive' },
  { ...standard, key: 'proxy', proxyMode: true },
  { ...standard, key: 'ads' },
  { ...standard, key: 'custom', detail: 'https://other.example/' },
  { ...standard, key: 'unsafe', api: 'https://127.0.0.1/api.php/provide/vod/' },
  { ...standard, key: 'tb_jar_12345678901234567890' },
];
it('only delegates public CMS endpoints and preserves source policy', () => {
  const config = {
    SourceConfig: [{ ...standard, weight: 50 }],
    ClientAdSourceApis: ['ads'],
    SiteConfig: { SearchDownstreamMaxPage: 2 },
  } as unknown as AdminConfig;
  const plan = mobileSources(sites, config);
  expect(plan.sources).toEqual([{ ...standard, weight: 50 }]);
  expect(plan.blocked.length).toBeGreaterThan(0);
  expect(plan.pages).toBe(2);
});
it('partitions without granting new access or retrying scripts', () => {
  expect(remoteSearch(sites, new URLSearchParams('local=plain'))).toEqual({
    sites: sites.slice(1),
    scripts: true,
  });
  expect(
    remoteSearch(sites, new URLSearchParams('retryLocal=plain,restricted'))
  ).toEqual({ sites: [standard], scripts: false });
  expect(
    remoteSearch(sites, new URLSearchParams('special=1&local=plain'))
  ).toEqual({ sites, scripts: true });
});
it('coalesces concurrent searches but does not retain script links', async () => {
  const script = {
    id: '1',
    key: 'demo',
    name: 'demo',
    updatedAt: 1,
    version: '1',
  };
  await Promise.all([
    searchScript(script, '剧', false),
    searchScript(script, '剧', false),
  ]);
  expect(executeSavedSourceScript).toHaveBeenCalledTimes(2);
  await searchScript(script, '剧', false);
  expect(executeSavedSourceScript).toHaveBeenCalledTimes(4);
});
