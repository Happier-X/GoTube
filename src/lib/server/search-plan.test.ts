import type { AdminConfig } from '@/lib/admin.types';

import { mobilePlan, mobileSources, remoteSearch } from './search-plan';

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
it('delegates dotted CMS keys only to capable phones and keeps server retries', () => {
  const config = {
    SourceConfig: [],
    SiteConfig: { DisableYellowFilter: true },
  } as unknown as AdminConfig;
  const source = { ...standard, key: 'video.example' };
  const catalog = [
    source,
    { ...source, key: 'bad..example' },
    { ...source, key: 'proxy.example', proxyMode: true },
    { ...source, key: 'key.example', api: standard.api + '?key=private' },
  ];
  const params = new URLSearchParams('plan=2&directPlan=2');
  expect(mobilePlan(catalog, config, params).sources).toHaveLength(0);
  expect(remoteSearch(catalog, params, config).sites).toEqual(catalog);
  params.set('dottedKeys', '1');
  expect(mobilePlan(catalog, config, params).sources.map((s) => s.key)).toEqual(
    [source.key]
  );
  expect(remoteSearch(catalog, params, config).sites).toEqual(catalog.slice(1));
  params.set('retryLocal', source.key);
  expect(remoteSearch(catalog, params, config).sites).toEqual([source]);
});

it('pages large direct plans without re-searching those sources on the server', () => {
  const all = Array.from({ length: 300 }, (_, i) => ({
    ...standard,
    key: 's' + i,
  }));
  const catalog = [...all, sites[1]];
  const config = {
    SourceConfig: [],
    SiteConfig: { DisableYellowFilter: true },
  } as unknown as AdminConfig;
  expect(
    mobilePlan(catalog, config, new URLSearchParams()).sources
  ).toHaveLength(24);
  const first = mobilePlan(catalog, config, new URLSearchParams('plan=2'));
  const last = mobilePlan(
    catalog,
    config,
    new URLSearchParams('plan=2&offset=256')
  );
  expect(first).toMatchObject({
    version: 2,
    total: 300,
    server: true,
    revision: expect.any(String),
  });
  expect(first.sources).toHaveLength(256);
  const initial = mobilePlan(
    catalog,
    config,
    new URLSearchParams('plan=2&delta=1')
  );
  if (!('blocks' in initial) || !initial.blocks)
    throw new Error('missing blocks');
  const delta = new URLSearchParams({
    plan: '2',
    delta: '1',
    blocks: initial.blocks.join(','),
  });
  const changed = catalog.map((s, i) =>
    i === 20 ? { ...s, name: '新名称' } : s
  );
  const patch = mobilePlan(changed, config, delta);
  expect(patch.sources).toHaveLength(16);
  expect(patch.sources[4].name).toBe('新名称');
  expect(patch).not.toHaveProperty('tailBlocks');
  const tail = mobilePlan(
    changed,
    config,
    new URLSearchParams('plan=2&delta=1&offset=256')
  );
  if (!('blocks' in tail) || !tail.blocks) throw new Error('missing tail');
  expect(tail.blocks).toHaveLength(3);
  expect(
    mobilePlan(
      changed,
      config,
      new URLSearchParams('plan=2&delta=1&known=old&manifest=1')
    )
  ).toMatchObject({ tailBlocks: tail.blocks });
  expect(mobilePlan(changed.slice(0, 16), config, delta)).toMatchObject({
    total: 16,
    sources: [],
  });
  if (!('revision' in first)) throw new Error('missing revision');
  const check = new URLSearchParams({ plan: '2', known: first.revision });
  expect(mobilePlan(catalog, config, check)).toMatchObject({
    unchanged: true,
    sources: [],
  });
  expect(mobilePlan(catalog.slice(1), config, check)).toMatchObject({
    unchanged: false,
    total: 299,
  });
  expect(last).toMatchObject({ revision: expect.any(String), total: 300 });
  expect([...first.sources, ...last.sources].map((s) => s.key)).toEqual(
    all.map((s) => s.key)
  );
  expect(
    remoteSearch(catalog, new URLSearchParams('directPlan=2'), config).sites
  ).toEqual([sites[1]]);
  expect(
    remoteSearch(catalog, new URLSearchParams('special=1&directPlan=2'), config)
      .sites
  ).toEqual(catalog);
  expect(
    remoteSearch(
      catalog,
      new URLSearchParams('retryLocal=s299,unknown'),
      config
    ).sites
  ).toEqual([all[299]]);
});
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
