import { boxMediaUrls, resolveBoxMedia } from '../tvbox-play.client';

const original = global.fetch;
const source = 'tb_t4_0123456789abcdefabcd';
const url = 'https://vod.example/1.m3u8?t=one%2Btwo';
const marker =
  '/api/source-script/play?' +
  new URLSearchParams({
    key: 'tvbox:' + source,
    sourceId: 'id+2',
    episodeIndex: '1',
  });
beforeEach(() => {
  global.fetch = jest
    .fn()
    .mockResolvedValue({ ok: true, json: async () => ({ url }) });
});
afterEach(() => {
  global.fetch = original;
  window.history.replaceState({}, '', '/');
});
it('resolves legacy TVBox episode markers on the current endpoint, retaining special-source scope', async () => {
  window.history.replaceState({}, '', '/duanju/play?special=1');
  const controller = new AbortController();
  expect(await resolveBoxMedia(marker, source, controller.signal)).toBe(url);
  const [path, init] = (global.fetch as jest.Mock).mock.calls[0];
  const parsed = new URL(path, window.location.origin);
  expect(parsed.pathname).toBe('/api/tvbox/play');
  expect(Object.fromEntries(parsed.searchParams)).toMatchObject({
    special: '1',
    format: 'json',
    sourceId: 'id+2',
    episodeIndex: '1',
    key: 'tvbox:' + source,
  });
  expect(init.signal).toBe(controller.signal);
});
it('avoids a resolver round trip for playable TVBox media and scopes proxy fallback to the site', async () => {
  expect(await resolveBoxMedia(url, source)).toBe(url);
  await expect(resolveBoxMedia(marker, 'wrong')).rejects.toThrow();
  expect(global.fetch).not.toHaveBeenCalled();
  const { src, proxy } = boxMediaUrls(url, source, false, false);
  expect(src).toBe(url);
  const params = new URL(proxy!, window.location.origin).searchParams;
  expect(Object.fromEntries(params)).toMatchObject({
    source,
    url,
    adblock: 'false',
  });
  expect(boxMediaUrls(url, source, true).src).toContain('/api/proxy/vod/m3u8?');
});
it('does not play a resolver error response as a video', async () => {
  (global.fetch as jest.Mock).mockResolvedValueOnce({ ok: false });
  await expect(resolveBoxMedia(marker, source)).rejects.toThrow();
});
