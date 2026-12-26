export {};

type FetchMock = jest.Mock<Promise<Response>, [RequestInfo | URL, RequestInit?]>;

const jsonResponse = (data: unknown, ok = true): Response =>
  ({
    ok,
    status: ok ? 200 : 500,
    json: async () => data,
  }) as Response;

const delay = (ms: number) =>
  new Promise<void>((resolve) => setTimeout(resolve, ms));

const apiPayload = {
  code: 200,
  message: '获取成功',
  list: [
    {
      id: '42',
      title: '测试影片',
      poster: 'https://img.example/poster.jpg',
      rate: '8.5',
      year: '2025',
    },
  ],
};

const listPayload = {
  items: [
    {
      id: '42',
      title: '测试影片',
      card_subtitle: '2025 / 剧情',
      pic: { large: '', normal: 'https://img.example/poster.jpg' },
      rating: { value: 8.5 },
    },
  ],
};

const installFetch = (
  handler: (url: string, init?: RequestInit) => Promise<Response> | Response
) => {
  const mock = jest.fn((input: RequestInfo | URL, init?: RequestInit) =>
    Promise.resolve(handler(String(input), init))
  ) as FetchMock;
  global.fetch = mock;
  return mock;
};

const originalFetch = global.fetch;

describe('豆瓣数据源自动优选', () => {
  beforeEach(() => {
    window.localStorage.clear();
    jest.resetModules();
  });

  afterEach(() => {
    global.fetch = originalFetch;
    jest.restoreAllMocks();
  });

  it('忽略旧版手动线路设置，优先选择测速最快的线路', async () => {
    localStorage.setItem('doubanDataSource', 'direct');
    localStorage.setItem('doubanDataSourceBackup', 'custom');
    localStorage.setItem('doubanProxyUrlBackup', 'https://old.invalid/');

    const actualRequests: string[] = [];
    const mock = installFetch(async (url) => {
      const decodedUrl = decodeURIComponent(url);
      const isProbe = decodedUrl.includes('limit=1');
      const isTencent = url.includes('m.douban.cmliussss.net');
      if (!isProbe) {
        actualRequests.push(url);
      }
      if (isTencent) {
        return jsonResponse(isProbe ? { items: [] } : listPayload);
      }
      if (isProbe) {
        await delay(30);
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, false);
    });

    const { getDoubanCategories: load } = await import('./douban.client');
    const result = await load({
      kind: 'movie',
      category: '热门',
      type: '全部',
      pageLimit: 2,
    });

    expect(result.list).toHaveLength(1);
    expect(result.list[0].title).toBe('测试影片');
    expect(actualRequests).toHaveLength(1);
    expect(actualRequests[0]).toContain('m.douban.cmliussss.net');
    expect(mock).toHaveBeenCalled();
    expect(JSON.stringify(mock.mock.calls)).not.toContain('old.invalid');

    await delay(40);
    const cached = JSON.parse(
      window.localStorage.getItem('doubanAutoSourceCacheV1') || '{}'
    );
    expect(cached.candidates?.[0]?.proxyType).toBe('cmliussss-cdn-tencent');
  });

  it('最快线路请求失败时按测速顺序回退', async () => {
    const actualRequests: string[] = [];
    installFetch(async (url) => {
      const decodedUrl = decodeURIComponent(url);
      const isProbe = decodedUrl.includes('limit=1');
      const isTencent = url.includes('m.douban.cmliussss.net');
      const isDirect = url.startsWith('/api/douban/categories');
      if (!isProbe) {
        actualRequests.push(url);
      }
      if (isTencent) {
        return jsonResponse(isProbe ? { items: [] } : {}, isProbe);
      }
      if (isDirect) {
        if (isProbe) {
          await delay(5);
          return jsonResponse({ items: [] });
        }
        return jsonResponse(apiPayload);
      }
      if (isProbe) {
        await delay(30);
        return jsonResponse({ items: [] });
      }
      return jsonResponse({}, false);
    });

    const { getDoubanCategories: load } = await import('./douban.client');
    const result = await load({
      kind: 'movie',
      category: '热门',
      type: '全部',
      pageLimit: 2,
    });

    expect(result.list[0].title).toBe('测试影片');
    expect(actualRequests).toHaveLength(2);
    expect(actualRequests[0]).toContain('m.douban.cmliussss.net');
    expect(actualRequests[1]).toMatch(/^\/api\/douban\/categories/);
    await delay(40);
  });
});
