/** @jest-environment node */
import type { AdminConfig } from '@/lib/admin.types';
import { getConfig } from '@/lib/config';
import { getCachedLiveChannels } from '@/lib/live';
import { pastedBox } from '@/lib/tvbox';
import { mergeBox } from './box-config';
import { pastedSubscription } from './box-paste';

const empty = { SourceConfig: [], LiveConfig: [] } as unknown as AdminConfig;

jest.mock('@/lib/config', () => ({ getConfig: jest.fn() }));
jest.mock('@/lib/db', () => ({ db: { saveAdminConfig: jest.fn() } }));

it.each([
  '#EXTM3U\n#EXTINF:-1,频道\nhttps://tv.example/live.m3u8',
  '电视,#genre#\n频道,https://tv.example/live.m3u8',
])('loads pasted channels without fetching a subscription', async (raw) => {
  const { url, preview, playlist } = pastedSubscription(raw);
  const key = preview.rows[0].key;
  const cfg = mergeBox(
    empty,
    url,
    preview,
    [key],
    false,
    false,
    {},
    { playlist }
  );
  (getConfig as jest.Mock).mockResolvedValue(cfg);
  const live = await getCachedLiveChannels(key);
  expect(live?.channels).toEqual([
    expect.objectContaining({
      name: '频道',
      url: 'https://tv.example/live.m3u8',
    }),
  ]);
  (getConfig as jest.Mock).mockResolvedValue(empty);
  expect(await getCachedLiveChannels(key)).toBeNull();
});

it('imports MyDouyin text rows and ignores duplicates, comments and private addresses', () => {
  const { url, preview } = pastedSubscription(
    [
      '# 我的片源',
      '电影|https://a.example/api',
      '剧集｜https://b.example/t4/list',
      '频道,https://c.example/at/xml/',
      '重复|https://a.example/api',
      '本地|http://127.0.0.1/api',
    ].join('\n')
  );
  expect(pastedBox(url)).toBe(true);
  expect(preview.rows.map((r) => [r.name, r.kind])).toEqual([
    ['电影', 'cms'],
    ['剧集', 't4'],
    ['频道', 'xml'],
  ]);
  const cfg = mergeBox(
    empty,
    url,
    preview,
    preview.rows.map((r) => r.key),
    true,
    false,
    {},
    { name: '家庭' }
  );
  expect(cfg.TVBoxSubscriptions[0]).toMatchObject({
    name: '家庭',
    auto: false,
    url,
  });
  expect(cfg.SourceConfig).toHaveLength(3);
});
it('parses whole TVBox documents without inventing a base for relative URLs', () => {
  const raw = JSON.stringify({
    sites: [
      { api: 'https://vod.example/api', name: '电影' },
      { api: './relative' },
    ],
    lives: [{ name: '电视', url: 'https://tv.example/list' }],
  });
  const { url, preview } = pastedSubscription(raw);
  expect(pastedSubscription(' ' + raw + '\n').url).toBe(url);
  expect(preview.rows[1].reason).toBeTruthy();
  const cfg = mergeBox(
    empty,
    url,
    preview,
    preview.rows.filter((r) => !r.reason).map((r) => r.key),
    false,
    false,
    {},
    { ua: 'Example/1' }
  );
  expect(cfg.LiveConfig?.[0]).toMatchObject({
    ua: 'Example/1',
    url: 'https://tv.example/list',
  });
  expect(cfg.SourceConfig).toHaveLength(1);
});
it('binds pasted M3U to a local subscription and rejects unusable input', () => {
  const raw = '#EXTM3U\n#EXTINF:-1,频道\nhttps://tv.example/live.m3u8';
  const { url, preview, playlist } = pastedSubscription(raw, '直播');
  expect(playlist).toBe(raw);
  expect(preview.rows[0]).toMatchObject({ kind: 'live', name: '直播', url });
  expect(() => pastedSubscription('#EXTM3U\nhttp://127.0.0.1')).toThrow();
  expect(() => pastedSubscription('x'.repeat(1024 * 1024 + 1))).toThrow();
  expect(() => pastedSubscription('无效内容')).toThrow();
});
it('keeps the subscription name and user agent when updating a remote feed', () => {
  const url = 'https://live.example/playlist';
  const { preview } = pastedSubscription(
    '{"lives":[{"name":"电视","url":"https://tv.example/live"}]}'
  );
  const keys = preview.rows.map((r) => r.key);
  const saved = mergeBox(
    empty,
    url,
    preview,
    keys,
    true,
    false,
    {},
    { name: '电视', ua: 'Example/2' }
  );
  const updated = mergeBox(saved, url, preview, keys, true, true);
  expect(updated.TVBoxSubscriptions[0]).toMatchObject({
    name: '电视',
    ua: 'Example/2',
    auto: true,
  });
  expect(updated.LiveConfig[0].ua).toBe('Example/2');
});
