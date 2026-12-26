import type { AdminConfig } from '@/lib/admin.types';
import { mobileSources, remoteSearch } from './search-plan';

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
it('partitions without granting new access', () => {
  expect(remoteSearch(sites, new URLSearchParams('local=plain'))).toEqual({
    sites: sites.slice(1),
  });
  expect(
    remoteSearch(sites, new URLSearchParams('retryLocal=plain,restricted'))
  ).toEqual({ sites: [standard] });
  expect(
    remoteSearch(sites, new URLSearchParams('special=1&local=plain'))
  ).toEqual({ sites });
});
