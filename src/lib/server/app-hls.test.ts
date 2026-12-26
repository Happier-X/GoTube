/** @jest-environment node */

import { NextRequest } from 'next/server';

import { GET as getPlaylist } from '@/app/api/proxy-m3u8/route';
import { GET as getSegment } from '@/app/api/proxy-m3u8/segment/route';
import { GET as getDetail } from '@/app/api/source-detail/route';
import { GET as resolveTVBox } from '@/app/api/tvbox/play/route';
import { getAvailableApiSites, getConfig } from '@/lib/config';
import { getDetailFromApiV2 } from '@/lib/downstream';

import { appHlsPlaybackURL } from './app-hls';

jest.mock('next/server', () => {
  // Jest 27's Node environment omits the host's Fetch API globals.
  const { runInThisContext } =
    jest.requireActual<typeof import('node:vm')>('node:vm');
  Object.assign(
    global,
    runInThisContext('({ Request, Response, Headers, fetch })')
  );
  return jest.requireActual('next/server');
});

jest.mock('@/lib/config', () => ({
  getAvailableApiSites: jest.fn(),
  getConfig: jest.fn(),
}));
jest.mock('@/lib/downstream', () => ({ getDetailFromApiV2: jest.fn() }));
jest.mock('@/lib/server/ssrf', () => ({
  validateProxyUrlServerSide: jest.fn(async () => true),
}));
jest.mock('@/lib/auth', () => ({
  getAuthInfoFromCookie: (request: NextRequest) =>
    request.headers.has('authorization') ? { username: 'viewer' } : null,
}));
jest.mock('@/lib/server/box-vod', () => ({
  boxPlay: jest.fn(async () => ({
    url: 'https://vod.example/watch?id=8',
    type: 'hls',
    headers: {},
  })),
}));

const site = new URL('https://moon.example');
const source = '源+1';
const original =
  'https://vod.example/dir/index.M3U8?auth=cdn%2Bkey&quality=a%2Fb';
const direct = 'https://vod.example/movie.mp4?q=.m3u8';
const token = 'public+token/中文';
const env = process.env;
const realFetch = global.fetch;
const fetchUpstream = jest.fn<Promise<Response>, [string, RequestInit]>();

function playbackRequest(path: string, ua = 'GoTube App/0.3.1 (Android)') {
  return new NextRequest(new URL(path, site), {
    headers: { Authorization: 'Bearer login-session', 'User-Agent': ua },
  });
}

function detailPath(adBlock: boolean) {
  return `/api/source-detail?id=1&source=${encodeURIComponent(
    source
  )}&fresh=1&adblock=${adBlock}`;
}

beforeEach(() => {
  process.env = {
    ...env,
    PASSWORD: 'site-password',
    NEXT_PUBLIC_PROXY_M3U8_TOKEN: token,
  };
  jest.mocked(getConfig).mockResolvedValue({
    SourceConfig: [{ key: source }],
    TVBoxSubscriptions: [{ keys: [source] }],
    ClientAdSourceApis: [source],
    SiteConfig: {
      CustomAdFilterCode: `function filterAdsFromM3U8(type: string, body: string) {
        return type === '${source}' ? body.replace('#EXTINF:4,\u005cnextra.ts\u005cn', '') : body;
      }`,
    },
  } as Awaited<ReturnType<typeof getConfig>>);
  jest
    .mocked(getAvailableApiSites)
    .mockResolvedValue([{ key: source }] as Awaited<
      ReturnType<typeof getAvailableApiSites>
    >);
  jest.mocked(getDetailFromApiV2).mockResolvedValue({
    episodes: [original, direct],
  } as Awaited<ReturnType<typeof getDetailFromApiV2>>);
  global.fetch = fetchUpstream as typeof fetch;
  fetchUpstream.mockReset();
});

afterEach(() => {
  process.env = env;
  global.fetch = realFetch;
  jest.restoreAllMocks();
});

test('原始分集不变，只有符合管理员名单和 App 开关的 HLS 生成去广告地址', async () => {
  const response = await getDetail(playbackRequest(detailPath(true)));
  const body = await response.json();
  expect(body.episodes).toEqual([original, direct]);
  expect(body.playbackUrls[1]).toBe('');
  const proxy = new URL(body.playbackUrls[0], site);
  expect(proxy.pathname).toBe('/api/proxy-m3u8');
  expect(proxy.searchParams.get('url')).toBe(original);
  expect(proxy.searchParams.get('source')).toBe(source);
  expect(proxy.searchParams.get('token')).toBe(token);
  expect(proxy.searchParams.has('sig')).toBe(false);
  expect(proxy.href).not.toContain('login-session');
  expect(
    (await (await getDetail(playbackRequest(detailPath(false)))).json())
      .playbackUrls
  ).toEqual(['', '']);

  jest
    .mocked(getConfig)
    .mockResolvedValue({ ClientAdSourceApis: [] } as unknown as Awaited<
      ReturnType<typeof getConfig>
    >);
  expect(
    (await (await getDetail(playbackRequest(detailPath(true)))).json())
      .playbackUrls
  ).toEqual(['', '']);
  expect(
    (
      await (
        await getDetail(playbackRequest(detailPath(true), 'Mozilla'))
      ).json()
    ).playbackUrls
  ).toBeUndefined();
  expect(
    (await getDetail(new NextRequest(new URL(detailPath(true), site)))).status
  ).toBe(401);
});

test('指定分集只签发该集的地址，旧客户端仍可获取整季地址', async () => {
  const episodes = Array.from(
    { length: 100 },
    (_, i) => `https://vod.example/show/${i}/playlist.m3u8`
  );
  jest
    .mocked(getAvailableApiSites)
    .mockResolvedValue([{ key: source, proxyMode: true }] as Awaited<
      ReturnType<typeof getAvailableApiSites>
    >);
  jest
    .mocked(getDetailFromApiV2)
    .mockResolvedValue({ episodes } as Awaited<
      ReturnType<typeof getDetailFromApiV2>
    >);
  const read = async (suffix: string) => {
    const response = await getDetail(
      playbackRequest(detailPath(false) + suffix)
    );
    expect(response.status).toBe(200);
    return response.text();
  };
  const full = await read('');
  const single = await read('&episodeIndex=78');
  expect(JSON.parse(full).playbackUrls.filter(Boolean)).toHaveLength(100);
  const data = JSON.parse(single);
  expect(data.episodes).toEqual(episodes);
  expect(data.playbackUrls).toHaveLength(100);
  expect(data.playbackUrls.filter(Boolean)).toEqual([data.playbackUrls[78]]);
  const url = new URL(data.playbackUrls[78], site);
  expect(url.searchParams.get('url')).toBe(episodes[78]);
  expect(url.searchParams.get('proxySegments')).toBe('true');
  expect(url.searchParams.has('sig')).toBe(true);
  expect(Buffer.byteLength(single)).toBeLessThan(Buffer.byteLength(full) / 3);
  const missing = JSON.parse(await read('&episodeIndex=1000000000'));
  expect(missing.playbackUrls).toHaveLength(100);
  expect(missing.playbackUrls.filter(Boolean)).toHaveLength(0);
});

test.each([404, 415])('清单返回 %i 时释放未读取的上游内容', async (status) => {
  const upstream = new Response('unread', {
    status: status === 404 ? 404 : 200,
    headers: { 'Content-Type': 'video/mp4' },
  });
  const cancel = jest.spyOn(upstream.body!, 'cancel');
  fetchUpstream.mockResolvedValueOnce(upstream);
  jest.spyOn(console, 'warn').mockImplementation(() => undefined);
  const detail = await getDetail(
    playbackRequest(detailPath(true) + '&episodeIndex=0')
  );
  const { playbackUrls } = await detail.json();
  const response = await getPlaylist(
    new NextRequest(new URL(playbackUrls[0], site))
  );
  expect(response.status).toBe(status);
  expect(cancel).toHaveBeenCalledTimes(1);
});

test('沿用客户端 UA 兼容分支并补齐公开 token 和源 key', async () => {
  const response = await getDetail(
    playbackRequest(detailPath(true).split('&adblock=')[0], 'OrionTV')
  );
  const { episodes } = await response.json();
  expect(episodes[1]).toBe(direct);
  const proxy = new URL(episodes[0]);
  expect(proxy.searchParams.get('source')).toBe(source);
  expect(proxy.searchParams.get('token')).toBe(token);
});

test('retains the original video ID only for a linked legacy source', async () => {
  const id = '旧剧/2+3';
  const path = detailPath(false).replace(
    'id=1',
    'id=' + encodeURIComponent(id)
  );
  expect((await getDetail(playbackRequest(path))).status).toBe(400);
  const linked = {
    key: source,
    name: 'linked',
    api: 'https://vod.example/api',
    tvboxKey: 'tb_cms_0123456789abcdefabcd',
  };
  jest.mocked(getAvailableApiSites).mockResolvedValueOnce([linked]);
  expect((await getDetail(playbackRequest(path))).status).toBe(200);
  expect(getDetailFromApiV2).toHaveBeenCalledWith(linked, id);
});

test('refuses a retired playlist before making an upstream request', async () => {
  const query = new URLSearchParams({ url: original, source: 'old', token });
  expect(
    (await getPlaylist(playbackRequest('/api/proxy-m3u8?' + query))).status
  ).toBe(403);
});

test('only subscribed TVBox resolvers may return an app HLS stream', async () => {
  const url = 'https://vod.example/watch?id=8';
  const path =
    '/api/tvbox/play?key=tvbox:' +
    encodeURIComponent(source) +
    '&sourceId=sub&episodeIndex=0&format=json';
  expect(
    (
      await resolveTVBox(
        playbackRequest(path.replace('tvbox:', '') + '&playUrl=raw')
      )
    ).status
  ).toBe(400);
  expect(
    (await resolveTVBox(playbackRequest(path.replace('tvbox:', 'tvbox:other'))))
      .status
  ).toBe(403);
  expect(
    (
      await resolveTVBox(
        playbackRequest(path.replace('episodeIndex=0', 'episodeIndex=0junk'))
      )
    ).status
  ).toBe(400);
  const response = await resolveTVBox(playbackRequest(path + '&adblock=true'));
  const body = await response.json();
  expect(body.url).toBe(url);
  expect(new URL(body.playbackUrl, site).searchParams.get('source')).toBe(
    source
  );
  expect(
    (
      await (
        await resolveTVBox(playbackRequest(path + '&adblock=false'))
      ).json()
    ).playbackUrl
  ).toBe('');
});

test('VOD 主清单、子清单、分段、密钥和初始化片段可匿名读取，去广告使用站点自定义规则', async () => {
  const vodURL =
    '/api/proxy/vod/m3u8?' + new URLSearchParams({ url: original, source });
  jest
    .mocked(getDetailFromApiV2)
    .mockResolvedValue({ episodes: [vodURL] } as Awaited<
      ReturnType<typeof getDetailFromApiV2>
    >);
  const { episodes, playbackUrls } = await (
    await getDetail(playbackRequest(detailPath(true)))
  ).json();
  expect(episodes).toEqual([vodURL]);
  const playlist = new URL(playbackUrls[0], site);
  expect(playlist.searchParams.get('proxySegments')).toBe('true');
  expect(playlist.searchParams.get('url')).toBe(original);
  const master = '#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=500000\nvariant\n';
  const variant =
    '#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI="key"\n#EXT-X-MAP:URI="init.mp4"\n#EXTINF:4,\nextra.ts\n#EXTINF:4,\nmain.ts?part=a%2Fb\n#EXT-X-ENDLIST\n';
  fetchUpstream
    .mockResolvedValueOnce(new Response(master))
    .mockResolvedValueOnce(new Response(variant))
    .mockResolvedValueOnce(
      new Response('range', {
        status: 206,
        headers: { 'Content-Range': 'bytes 0-4/10' },
      })
    );
  const masterText = await (
    await getPlaylist(new NextRequest(playlist))
  ).text();
  const child = new URL(masterText.trim().split('\n').at(-1)!, playlist);
  expect(child.searchParams.get('url')).toBe('https://vod.example/dir/variant');
  expect(child.searchParams.get('token')).toBe(token);
  const childText = await (await getPlaylist(new NextRequest(child))).text();
  expect(childText).not.toContain('extra.ts');
  expect(childText.match(/URI="\.\/proxy-m3u8\/segment\?/g)).toHaveLength(2);
  const segment = new URL(
    childText
      .split('\n')
      .find((line) => line.startsWith('./proxy-m3u8/segment?'))!,
    child
  );
  expect(segment.searchParams.get('url')).toBe(
    'https://vod.example/dir/main.ts?part=a%2Fb'
  );
  const partial = await getSegment(
    new Request(segment, { headers: { Range: 'bytes=0-4' } })
  );
  expect(partial.status).toBe(206);
  expect(await partial.text()).toBe('range');
  expect(fetchUpstream.mock.calls[2][0]).toBe(
    'https://vod.example/dir/main.ts?part=a%2Fb'
  );
  expect(fetchUpstream.mock.calls[2][1].headers).toMatchObject({
    Range: 'bytes=0-4',
  });
  expect(fetchUpstream.mock.calls[2][1].headers).not.toHaveProperty(
    'Authorization'
  );

  const invalid = new URL(segment);
  invalid.searchParams.set('url', 'https://vod.example/other.ts');
  expect((await getSegment(new Request(invalid))).status).toBe(401);
  invalid.searchParams.delete('sig');
  expect((await getSegment(new Request(invalid))).status).toBe(401);
  const noToken = new URL(playlist);
  noToken.searchParams.delete('token');
  expect((await getPlaylist(new NextRequest(noToken))).status).toBe(401);
  jest
    .spyOn(Date, 'now')
    .mockReturnValue(Number(segment.searchParams.get('expires')));
  expect((await getSegment(new Request(segment))).status).toBe(401);
});

test('关闭过滤时保留管理员 VOD 全量代理，且无公开 token 的站点也能签发媒体地址', async () => {
  delete process.env.NEXT_PUBLIC_PROXY_M3U8_TOKEN;
  jest
    .mocked(getAvailableApiSites)
    .mockResolvedValue([{ key: source, proxyMode: true }] as Awaited<
      ReturnType<typeof getAvailableApiSites>
    >);
  const { playbackUrls } = await (
    await getDetail(playbackRequest(detailPath(false)))
  ).json();
  const playlist = new URL(playbackUrls[0], site);
  expect(playlist.searchParams.get('adblock')).toBe('false');
  expect(playlist.searchParams.has('token')).toBe(false);
  expect(playbackUrls[1]).toBe('');
  fetchUpstream.mockResolvedValueOnce(
    new Response('#EXTM3U\n#EXTINF:4,\nextra.ts\n')
  );
  const response = await getPlaylist(new NextRequest(playlist));
  expect(response.status).toBe(200);
  expect(await response.text()).toContain(
    encodeURIComponent('https://vod.example/dir/extra.ts')
  );
});

test.each([
  '',
  '/api/source-script/play?url=https://vod.example/index.m3u8',
  'https://user:password@vod.example/index.m3u8',
  'file:///index.m3u8',
  'https://vod.example/watch?q=.m3u8',
  '/api/proxy/vod/m3u8?url=/relative',
  '/api/proxy-m3u8?url=https%3A%2F%2Fmoon.example%2Fapi%2Fprivate.m3u8',
  'https://moon.example/api/live/proxy/index.m3u8',
])('不改写不适用的地址 %s', (input) => {
  expect(appHlsPlaybackURL(input, site, source, true, false)).toBe('');
});
