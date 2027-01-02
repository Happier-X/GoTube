/** @jest-environment node */
import { ReadableStream } from 'node:stream/web';
import { TextDecoder, TextEncoder } from 'node:util';
import type { AdminConfig } from '@/lib/admin.types';
import {
  approvePhoneRows,
  cleanBoxParses,
  mergeBox,
  parseBox,
} from './box-config';
import { mobilePlan, mobileSources } from './search-plan';
import { publicHttp, readBox } from './box-http';
import { tvboxPlayPath } from '@/lib/tvbox';
import {
  boxCategories,
  boxPage,
  boxVideos,
  boxDetail,
  boxPlay,
  boxResults,
} from './box-vod';

jest.mock('@/lib/server/ssrf', () => ({
  ...jest.requireActual('@/lib/server/ssrf'),
  validateProxyUrlServerSide: async () => true,
}));
const base = 'https://site.example/dir/main.json';
const raw = JSON.stringify({
  sites: [
    { key: 'A', name: '普通', api: './vod?token=abc', type: 1 },
    { key: 'dup', api: './vod?token=abc' },
    { key: 'B', api: '/xml', type: 0 },
    { key: 'C', api: '/drpy/api/test', type: 4, ext: { id: 'xx' } },
    { key: 'D', api: './rule.js', type: 3 },
    { key: 'E', api: './drpy2.min.js', type: 3, ext: './drama.js' },
    { key: 'F', api: 'csp_Test', type: 3 },
    { key: 'bad', api: 'http://127.0.0.1/' },
  ],
  spider: './plugin.jar;md5;abc',
  lives: [{ name: '频道', url: './tv.m3u', epg: '/epg.xml' }],
});
const original = global.fetch;
const env = process.env.TVBOX_RUNTIMES;
beforeEach(() => {
  delete process.env.TVBOX_RUNTIMES;
  global.fetch = jest.fn();
});
afterEach(() => {
  global.fetch = original;
  if (env === undefined) delete process.env.TVBOX_RUNTIMES;
  else process.env.TVBOX_RUNTIMES = env;
});
Object.assign(global, { TextDecoder, TextEncoder });
const mock = (text: string) =>
  (global.fetch as jest.Mock).mockResolvedValueOnce({
    ok: true,
    status: 200,
    body: new ReadableStream({
      start(controller) {
        controller.enqueue(Buffer.from(text));
        controller.close();
      },
    }),
  });
const config = { SourceConfig: [], LiveConfig: [] } as unknown as AdminConfig;
it('routes an approved Guard source through the host without publishing the endpoint', async () => {
  const preview = parseBox(raw.replace('csp_Test', 'csp_TestGuard'), base);
  const row = preview.rows.find((r) => r.kind === 'jar')!;
  const keys = [row.key];
  const approved = approvePhoneRows(preview, keys, {
    [row.phone!.jar]: { sha256: 'a'.repeat(64), hosts: [] },
  });
  const saved = mergeBox(config, base, preview, keys, true, false, approved);
  const cfg = { ...saved, SiteConfig: {} } as AdminConfig;
  const site = cfg.SourceConfig[0];
  const params = new URLSearchParams('plan=2&spider=1');
  expect(mobileSources([site], cfg).sources).toHaveLength(1);
  process.env.TVBOX_RUNTIMES = JSON.stringify({
    [row.key]: 'http://127.0.0.1:9978/test-private/' + row.key,
  });
  const plan = mobilePlan([site], cfg, params);
  expect(plan).toMatchObject({ server: true, sources: [], serverPlugins: keys });
  expect(JSON.stringify(plan)).not.toContain('test-private');
  expect(mobilePlan([], cfg, params)).not.toHaveProperty('serverPlugins');
  const item = { vod_id: '7', vod_name: '心诉' };
  mock(JSON.stringify({ list: [item] }));
  expect((await boxPage(site, 'search', '心诉')).list).toEqual([item]);
  mock(JSON.stringify({ list: [{ ...item, vod_play_from: 'demo', vod_play_url: '第4集$episode4' }] }));
  expect((await boxDetail(site, '7')).episodes_titles).toEqual(['第4集']);
  mock(JSON.stringify({ parse: 0, url: 'https://video.example/4.mp4' }));
  expect((await boxPlay(site, '7', 0)).url).toBe('https://video.example/4.mp4');
  const calls = (global.fetch as jest.Mock).mock.calls.map(([url]) => new URL(url));
  expect(calls.map((u) => u.searchParams.get('do'))).toEqual(['search', 'detail', 'player']);
  expect(calls[2].searchParams.get('id')).toBe('episode4');
});
it('restricts first-use plugins to capable phones and preserves the approved rule', () => {
  const preview = parseBox(raw, base);
  const row = preview.rows.find((r) => r.kind === 'jar');
  if (!row?.phone) throw new Error('missing fixture');
  const keys = [row.key];
  const approve = (sha256: string, devicePin = true) =>
    approvePhoneRows(preview, keys, {
      [row.phone?.jar || '']: { sha256, devicePin, hosts: [] },
    });
  expect(() => approve('', false)).toThrow();
  expect(() => approve('b'.repeat(64))).toThrow();
  const local = approve('');
  const cfg = {
    ...mergeBox(config, base, preview, keys, true, false, local),
    SiteConfig: { DisableYellowFilter: true },
  } as AdminConfig;
  expect(mobileSources(cfg.SourceConfig, cfg, true).sources).toEqual([]);
  expect(
    mobileSources(cfg.SourceConfig, cfg, true, true).sources[0].plugin
  ).toMatchObject({ ...row.phone, devicePin: true, sha256: '' });
  const pinned = mergeBox(
    config,
    base,
    preview,
    keys,
    true,
    false,
    approve('b'.repeat(64), false)
  );
  expect(() =>
    mergeBox(pinned, base, preview, keys, true, false, local)
  ).toThrow();
});
it('only delegates an explicitly pinned Spider to an authorized phone', () => {
  const preview = parseBox(raw, base);
  const jar = preview.rows.find((r) => r.kind === 'jar')!;
  expect(jar.phone).toEqual({
    jar: 'https://site.example/dir/plugin.jar',
    spider: 'Test',
    siteKey: 'F',
    ext: '',
  });
  const keys = [jar.key];
  expect(() => approvePhoneRows(preview, keys, {})).toThrow();
  const approve = (hosts: string[]) =>
    approvePhoneRows(preview, keys, {
      [jar.phone!.jar]: { sha256: 'b'.repeat(64), hosts, spider: 'Other' },
    });
  expect(() => approve(['127.0.0.1'])).toThrow();
  const pins = approve(['media.example']);
  const saved = mergeBox(config, base, preview, keys, true, false, pins);
  const cfg = {
    ...saved,
    SiteConfig: { DisableYellowFilter: true },
  } as AdminConfig;
  expect(mobileSources([], cfg).sources).toEqual([]);
  const plan = mobileSources(saved.SourceConfig, cfg);
  expect(plan.sources[0]).toMatchObject({
    key: jar.key,
    api: '',
    plugin: { spider: 'Test', hosts: ['media.example'] },
  });
  expect(JSON.stringify(plan)).not.toContain(base);
  expect(
    mobileSources(saved.SourceConfig, { ...cfg, SpecialSourceApis: keys })
      .sources
  ).toEqual([]);
  const changed = parseBox(raw.replace('csp_Test', 'csp_Other'), base);
  expect(() => mergeBox(cfg, base, changed, keys, true, true)).toThrow();
  expect(() =>
    mergeBox(
      cfg,
      base,
      parseBox(raw.replace('plugin.jar', 'other.jar'), base),
      keys,
      true,
      true
    )
  ).toThrow();
  expect(
    mergeBox(cfg, base, preview, keys, true, true).TVBoxSubscriptions[0].android
  ).toEqual(pins);
});
it('normalizes Android class names and keeps each original subscription key', () => {
  const sites = [
    'Example',
    'csp_Example',
    'com.github.catvod.spider.Example',
    'csp_com.github.catvod.spider.Example',
  ].map((api, i) => ({
    key: '来源' + i,
    type: 3,
    api,
    ext: { group: i },
  }));
  const { rows } = parseBox(
    JSON.stringify({ spider: './example.jar', sites }),
    base
  );
  expect(rows.map((row) => row.phone)).toEqual(
    sites.map((site) => ({
      jar: 'https://site.example/dir/example.jar',
      spider: 'Example',
      siteKey: site.key,
      ext: JSON.stringify(site.ext),
    }))
  );
});
it('does not offer invalid classes or credential-bearing downloads to phones', () => {
  for (const spider of [
    'http://public.example/plugin.jar',
    'https://jar.example/plugin?token=secret',
    'https://127.0.0.1/private',
  ]) {
    expect(
      parseBox(
        JSON.stringify({ spider, sites: [{ api: 'csp_Example' }] }),
        base
      ).rows[0].phone
    ).toBeUndefined();
  }
  expect(
    parseBox(raw.replace('csp_Test', 'csp_../Other'), base).rows[5].phone
  ).toBeUndefined();
});
it('reads nested repositories, comments, base64, M3U and relative URLs', () => {
  expect(
    parseBox(
      "{storeHouse:[{sourceName:'仓',sourceUrl:'../box'}], // more\nurls:[{url:'./line'}],}",
      base
    ).folders.map((f) => f.url)
  ).toEqual(['https://site.example/box', 'https://site.example/dir/line']);
  expect(
    parseBox('#EXTM3U\n#EXTINF:-1,台\nhttps://cdn.example/live', base).rows[0]
      .kind
  ).toBe('live');
  const { rows } = parseBox(Buffer.from(raw).toString('base64'), base);
  expect(rows.map((r) => r.kind)).toEqual([
    'cms',
    'xml',
    't4',
    'js',
    'drpy',
    'jar',
    'unknown',
    'live',
  ]);
  expect(rows[0].url).toBe('https://site.example/dir/vod?token=abc');
  expect(rows.filter((r) => r.reason)).toHaveLength(4);
  expect(rows[7].epg).toBe('https://site.example/epg.xml');
});
it('merges approved sources only and respects disabled and deleted entries', () => {
  const preview = parseBox(raw, base);
  const keys = preview.rows.map((r) => r.key);
  const saved = mergeBox(config, base, preview, keys, true);
  expect(saved.SourceConfig).toHaveLength(3);
  expect(saved.LiveConfig).toHaveLength(1);
  saved.SourceConfig[0].disabled = true;
  saved.SourceConfig.pop();
  const fresh = mergeBox(
    saved,
    base,
    parseBox(raw.replace('./vod?', './new?'), base),
    saved.TVBoxSubscriptions![0].keys,
    true,
    true
  );
  expect(fresh.SourceConfig).toHaveLength(2);
  expect(fresh.SourceConfig[0]).toMatchObject({
    disabled: true,
    api: 'https://site.example/dir/new?token=abc',
  });
  expect(fresh.LiveConfig).toHaveLength(1);
  expect(config.SourceConfig).toHaveLength(0);
});
it('blocks local URLs, credentials, unsafe redirects and oversized bodies', async () => {
  for (const url of [
    'http://127.1',
    'http://[::1]/',
    'file:///test',
    'http://a:b@site.example',
    'http://169.254.169.254',
  ])
    expect(publicHttp(url)).toBe('');
  (global.fetch as jest.Mock).mockResolvedValueOnce({
    status: 302,
    headers: { get: () => 'http://10.0.0.1/' },
  });
  await expect(readBox(base)).rejects.toThrow();
  mock('12345');
  await expect(readBox(base, { limit: 4 })).rejects.toThrow();
  expect(global.fetch).toHaveBeenCalledTimes(2);
});
it('supports JSON search without episodes, signed media URLs and XML details', async () => {
  const [cms, xml] = parseBox(raw, base).rows.map((r) => ({
    ...r,
    api: r.url,
  }));
  mock('{"list":[{"vod_id":1234567890123456789,"vod_name":"电影"}]}');
  const results = await boxResults(cms, 'search', '电影');
  expect(results[0].id).toBe('1234567890123456789');
  mock(
    JSON.stringify({
      list: [
        {
          vod_id: 1,
          vod_name: '剧',
          vod_play_url: '片$https://cdn.example/a.mp4?x=1',
        },
      ],
    })
  );
  expect((await boxDetail(cms, '1')).episodes[0]).toContain('.mp4?x=1');
  mock(
    '<rss><list><video><id>2</id><name>XML</name><dl><dd flag="hls">正片$https://cdn.example/b.m3u8?t=1</dd></dl></video></list></rss>'
  );
  expect((await boxDetail(xml, '2')).episodes_titles).toEqual(['正片']);
  expect((global.fetch as jest.Mock).mock.calls[0][0]).toContain('token=abc&');
});
it('keeps the historical CMS source and unencoded video ID when using a TVBox row', async () => {
  const site = {
    key: 'legacy',
    name: '旧点播',
    api: 'https://media.example/vod',
    tvboxKey: 'tb_cms_12345678901234567890',
  };
  const rawId = 'tb64_old/abc+1';
  const body = JSON.stringify({
    list: [
      {
        vod_id: rawId,
        vod_name: '节目',
        vod_play_url: '第1集$https://media.example/test.m3u8',
      },
    ],
  });
  mock(body);
  expect((await boxResults(site, 'search', '节目'))[0]).toMatchObject({
    source: 'legacy',
    id: rawId,
  });
  mock(body);
  expect((await boxDetail(site, rawId)).id).toBe(rawId);
  const detail = new URL((global.fetch as jest.Mock).mock.calls[1][0]);
  expect(detail.searchParams.get('ids')).toBe(rawId);
  expect(detail.searchParams.get('ac')).toBe('videolist');
});
it('uses the T4 home filter, search pagination and long form protocol', async () => {
  const row = parseBox(raw, base).rows.find((r) => r.kind === 't4')!;
  const site = { key: row.key, name: row.name, api: row.url };
  mock('{"class":[{"type_id":"7","type_name":"剧集"}]}');
  await boxCategories(site);
  mock('{"list":[]}');
  await boxPage(site, 'search', '片名', 1, true);
  const url = new URL(site.api);
  const extend = '剧'.repeat(334);
  url.searchParams.set('extend', extend);
  url.searchParams.set('channel', 'test');
  mock('{"list":[]}');
  await boxPage({ ...site, api: url.href }, 'search', '片名', 2, true);
  const calls = (global.fetch as jest.Mock).mock.calls;
  expect(new URL(calls[0][0]).searchParams.get('filter')).toBe('true');
  const search = new URL(calls[1][0]).searchParams;
  expect(search.get('quick')).toBe('false');
  expect(search.has('pg')).toBe(false);
  const [target, request] = calls[2];
  expect(new URL(target).search).toBe('?channel=test');
  expect(request.method).toBe('POST');
  expect(Object.fromEntries(request.body)).toEqual({
    extend, wd: '片名', quick: 'false', pg: '2',
  });
});

it('accepts nested T4 media and respects both layers of parse flags', async () => {
  const row = parseBox(raw, base).rows.find((r) => r.kind === 't4')!;
  const site = { key: row.key, name: row.name, api: row.url };
  const url = 'https://media.example/video.m3u8';
  mock('{"list":[{"vod_id":"nested","vod_name":"剧","vod_play_url":"01$token"}]}');
  mock(JSON.stringify({ data: { url } }));
  await expect(boxPlay(site, 'nested', 0)).resolves.toMatchObject({ url });
  mock(JSON.stringify({ parse: 1, data: { url } }));
  await expect(boxPlay(site, 'nested', 0)).rejects.toThrow('直连');
  mock(JSON.stringify({ data: { url, jx: '1' } }));
  await expect(boxPlay(site, 'nested', 0)).rejects.toThrow('直连');
});

it.each(['js', 'drpy', 'jar', 't4'])(
  'routes %s through its own detail and player protocol',
  async (kind) => {
    const row = parseBox(raw, base).rows.find((r) => r.kind === kind)!;
    process.env.TVBOX_RUNTIMES = JSON.stringify({
      [row.key]: 'https://runtime.example/api/demo',
    });
    const site = { key: row.key, name: row.name, api: row.url };
    mock(
      JSON.stringify({
        list: [
          {
            vod_id: 'vid',
            vod_name: '测试',
            vod_play_from: 'line',
            vod_play_url: '01$opaque-id',
          },
        ],
      })
    );
    const detail = await boxDetail(site, 'vid');
    const path = tvboxPlayPath(detail.episodes[0]);
    expect(path).toMatch(/^\/api\/tvbox\/play\?/);
    expect(tvboxPlayPath(path!)).toBe(path);
    expect(detail.episodes[0]).toMatch(/^\/api\/source-script\/play\?/);
    mock(JSON.stringify({ parse: 0, url: 'https://cdn.example/watch.m3u8' }));
    expect((await boxPlay(site, 'vid', 0)).type).toBe('hls');
    const url = new URL((global.fetch as jest.Mock).mock.calls[1][0]);
    expect(url.hostname).toBe(
      kind === 't4' ? 'site.example' : 'runtime.example'
    );
    expect(url.searchParams.get(kind === 'jar' ? 'id' : 'play')).toBe(
      'opaque-id'
    );
    expect(url.searchParams.get('flag')).toBe('line');
  }
);

it('round trips non-alphanumeric identifiers without adding URL parameters', async () => {
  const row = parseBox(raw, base).rows[0];
  const site = { ...row, api: row.url };
  const id = '/集/1?&pg=9';
  const doc = JSON.stringify({
    list: [
      {
        vod_id: id,
        vod_name: '测试',
        vod_play_url: '播放$https://video.example/a.mp4',
      },
    ],
  });
  mock(doc);
  const [item] = await boxResults(site, 'search', 'id-test');
  expect(item.id).toMatch(/^[\w-]+$/);
  mock(doc);
  await boxDetail(site, item.id);
  const params = new URL((global.fetch as jest.Mock).mock.calls[1][0])
    .searchParams;
  expect(params.get('ids')).toEqual(id);
  expect(params.has('pg')).toBe(false);
});

it('requires review for a replacement host', () => {
  const preview = parseBox(raw, base);
  const keys = [preview.rows[0].key];
  const cfg = mergeBox(config, base, preview, keys, true);
  const changed = parseBox(
    raw.replace('./vod?', 'https://replacement.example/vod?'),
    base
  );
  expect(() => mergeBox(cfg, base, changed, keys, true, true)).toThrow();
  expect(cfg.SourceConfig[0].api).toMatch(/^https:\/\/site.example/);
});

it('separates bare site definitions from warehouse links and resolves live shorthand', () => {
  const preview = parseBox(
    `[
    {key:'cms',api:'./vod',url:'./not-a-folder'},
    {key:'plugin',type:3,api:'csp_Example',jar:'./example.jar'},
    './folder.json',{sourceUrl:'./folder.json'},'http://127.0.0.1/'
  ]`,
    base
  );
  expect(preview.folders.map((f) => f.url)).toEqual([
    'https://site.example/dir/folder.json',
  ]);
  expect(preview.rows.map((r) => r.kind)).toEqual(['cms', 'jar']);
  expect(preview.rows[1].phone?.spider).toBe('Example');
  const single = parseBox(
    `{sites:{api:'./vod'},lives:['./live.m3u',{name:'频道',url:'./channel.txt'}]}`,
    base
  );
  expect(single.rows.map((r) => r.url)).toEqual([
    'https://site.example/dir/vod',
    'https://site.example/dir/live.m3u',
    'https://site.example/dir/channel.txt',
  ]);
  expect(single.rows[0].key).toBe(
    parseBox(`{sites:[{api:'./vod'}]}`, base).rows[0].key
  );
});

it('reads bare and wrapped video lists without losing large IDs or overriding explicit lists', async () => {
  const site = {
    key: 'tb_cms_0123456789abcdefabcd',
    name: 'demo',
    api: 'https://site.example/wrapped',
  };
  const row = `{"vod_id":1234567890123456789,"vod_name":"剧","vod_play_url":"正片$https://cdn.example/movie.mp4"}`;
  for (const [body, pages] of [
    [`\ufeff[${row}]`, 0],
    [`{"pagecount":2,"data":[${row}]}`, 2],
    [`{"data":{"pagecount":"3","list":[null,${row}]}}`, 3],
    [`{"pagecount":4,"data":{"pagecount":7,"list":[${row}]}}`, 4],
  ] as const) {
    mock(body);
    const data = await boxPage(site, 'search', '剧', 1, true, 1000);
    expect(data.pageCount).toBe(pages);
    expect(boxVideos(site, data.list)[0]).toMatchObject({
      id: '1234567890123456789',
      episodes: ['https://cdn.example/movie.mp4'],
    });
  }
  mock(`{"data":{"class":[{"type_id":1,"type_name":"电影"}]}}`);
  expect(await boxCategories(site)).toEqual([
    { id: '1', name: '电影', pid: '0' },
  ]);
  mock(`{"list":[],"data":[${row}]}`);
  expect((await boxPage(site, 'search', '剧', 1, true, 1000)).list).toEqual([]);
  mock(`{"list":false,"data":[${row}]}`);
  await expect(boxPage(site, 'search', '剧', 1, true, 1000)).rejects.toThrow();
});

it('applies address and size checks to short repository and live entries', () => {
  const invalid = parseBox(`{lives:'http://127.0.0.1/live.m3u'}`, base);
  expect(invalid.rows[0]).toMatchObject({ kind: 'unknown', url: '' });
  expect(() =>
    parseBox(`{urls:['file:///tmp/a','http://10.0.0.1/']}`, base)
  ).toThrow();
  const links = Array.from({ length: 200 }, (_, i) => `./${i}.json`);
  expect(
    parseBox(JSON.stringify([...links, links[0]]), base).folders
  ).toHaveLength(200);
  expect(() =>
    parseBox(JSON.stringify([...links, './extra.json']), base)
  ).toThrow('订阅过大');
});

it('uses TVBox XML categories, distinct pages and existing query parameters', async () => {
  const site = {
    key: 'tb_xml_0123456789abcdefabcd',
    name: 'xml',
    api: 'https://site.example/vod?token=fixture',
  };
  mock('<rss><class><ty id="7">短剧</ty></class></rss>');
  expect(await boxCategories(site)).toEqual([
    { id: '7', name: '短剧', pid: '0' },
  ]);
  mock(
    '<rss><list pagecount="3" recordcount="50"><video><id>2</id><name>XML</name><dl><dd flag="hls">正片$https://cdn.example/b.m3u8</dd></dl></video></list></rss>'
  );
  const data = await boxPage(site, 'category', '7', 2);
  expect(data).toMatchObject({ total: 50, pageCount: 3 });
  expect(boxVideos(site, data.list)[0]).toMatchObject({
    id: '2',
    episodes: ['https://cdn.example/b.m3u8'],
  });
  const url = new URL((global.fetch as jest.Mock).mock.calls[1][0]);
  expect(Object.fromEntries(url.searchParams)).toMatchObject({
    ac: 'videolist',
    pg: '2',
    t: '7',
    token: 'fixture',
  });
  mock('<rss><list><video><id>1</id><name>One</name></video></list></rss>');
  expect((await boxPage(site, 'category', '7', 1)).list[0].vod_id).toBe('1');
  expect(await boxPage(site, 'category', '7', 2)).toEqual(data);
  expect(global.fetch).toHaveBeenCalledTimes(3);
});
it('rejects standalone APIs and invalid pagination before contacting an upstream', async () => {
  const site = { key: 'old', name: 'Old', api: base };
  await expect(boxPage(site, 'search', 'test')).rejects.toThrow();
  await expect(boxCategories(site)).rejects.toThrow();
  await expect(
    boxPage({ ...site, key: 'tb_xml_0123456789abcdefabcd' }, 'category', '7', 0)
  ).rejects.toThrow();
  expect(global.fetch).not.toHaveBeenCalled();
});

it('pins the DRPY rule instead of its interpreter and gates scripts on device support', () => {
  const preview = parseBox(raw, base);
  const [js, dr] = preview.rows.slice(3, 5);
  expect(js.phone).toMatchObject({
    engine: 'js',
    jar: 'https://site.example/dir/rule.js',
    spider: 'js',
  });
  expect(dr.phone).toMatchObject({
    engine: 'drpy',
    jar: 'https://site.example/dir/drama.js',
    spider: 'drpy',
    ext: '',
  });
  const keys = [js.key, dr.key];
  const pin = { sha256: 'a'.repeat(64), hosts: [] };
  const pins = approvePhoneRows(preview, keys, {
    [js.phone!.jar]: pin,
    [dr.phone!.jar]: pin,
  });
  const cfg = {
    ...mergeBox(config, base, preview, keys, true, false, pins),
    SiteConfig: { DisableYellowFilter: true },
  } as AdminConfig;
  expect(mobileSources(cfg.SourceConfig, cfg).sources).toEqual([]);
  expect(
    mobileSources(cfg.SourceConfig, cfg, true).sources.map((s) => s.key)
  ).toEqual(keys);
  expect(() =>
    mergeBox(
      cfg,
      base,
      parseBox(raw.replace('drama.js', 'other.js'), base),
      [dr.key],
      true,
      true
    )
  ).toThrow();
  for (const ext of [
    '',
    'http://demo.example/a.js',
    './a.js?key=secret',
    './bad.txt',
  ]) {
    expect(
      parseBox(
        JSON.stringify({ sites: [{ api: './drpy2.min.js', ext }] }),
        base
      ).rows[0].phone
    ).toBeUndefined();
  }
});

it('keeps only safe type-1 JSON parsers and shares them with mobile plan sources', () => {
  const preview = parseBox(
    JSON.stringify({
      sites: [
        {
          key: 'c',
          name: 'C',
          type: 1,
          api: 'https://vod.example/api.php/provide/vod',
        },
      ],
      parses: [
        {
          name: 'ok',
          type: 1,
          url: 'https://parse.example/json',
          flags: ['qq'],
          headers: { Referer: 'https://ref.example/', Cookie: 'secret' },
        },
        { name: 'web', type: 0, url: 'https://parse.example/web' },
        { name: 'http', type: 1, url: 'http://parse.example/json' },
        { name: 'local', type: 1, url: 'https://127.0.0.1/json' },
      ],
    }),
    base
  );
  expect(preview.parses).toHaveLength(1);
  expect(preview.parses?.[0]).toMatchObject({
    url: 'https://parse.example/json',
    flags: ['qq'],
    headers: { Referer: 'https://ref.example/' },
  });
  expect(cleanBoxParses(preview.parses)).toHaveLength(1);
  const cfg = {
    SourceConfig: [],
    LiveConfig: [],
    TVBoxSubscriptions: [],
    SiteConfig: {},
  } as unknown as AdminConfig;
  const saved = mergeBox(
    cfg,
    base,
    preview,
    preview.rows.map((r) => r.key),
    true
  );
  expect(saved.TVBoxSubscriptions?.[0]?.parses).toHaveLength(1);
  const plans = mobileSources(
    (saved.SourceConfig || []).map((s) => ({
      key: s.key,
      name: s.name,
      api: s.api,
    })),
    saved,
    false,
    false,
    true
  );
  expect(plans.sources[0]?.parses).toHaveLength(1);
});
