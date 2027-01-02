import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createHash } from 'node:crypto';
import { prepare } from './prepare.mjs';
import { verify } from './verify.mjs';

const key = 'tb_jar_' + 'a'.repeat(20);
const bytes = Buffer.from('504b03040001', 'hex');
const sha256 = createHash('sha256').update(bytes).digest('hex');
const pin = { siteKey: 'provider', spider: 'ExampleGuard', ext: 'x', sha256 };
const sub = (extra) => ({
  keys: [key],
  android: { [key]: { ...pin, ...extra } },
});

test('only stages reviewed entries and does not copy unrelated settings', () => {
  const value = prepare(sub({ jar: 'https://private.example/a.jar' }), bytes);
  assert.deepEqual(value.config.sites[key], {
    siteKey: 'provider',
    spider: 'ExampleGuard',
    ext: 'x',
  });
  assert.equal(
    value.endpoints[key],
    'http://127.0.0.1:9978/' + value.config.token + '/' + key
  );
  assert.notEqual(prepare(sub(), bytes).config.token, value.config.token);
});
test('rejects changed archives, device pins, arbitrary classes and stale approvals', () => {
  for (const entry of [
    { sha256: '0'.repeat(64) },
    { devicePin: true },
    { spider: 'Other' },
    { spider: '../BadGuard' },
  ])
    assert.throws(() => prepare(sub(entry), bytes));
  assert.throws(() => prepare({ ...sub(), keys: [] }, bytes));
  assert.throws(() => prepare(sub(), bytes, 65536));
});

test('probe uses the same private endpoint for search, detail and player', async () => {
  const endpoint = prepare(sub(), bytes).endpoints[key];
  const replies = [
    { list: [{ vod_id: '7', vod_name: '心诉' }] },
    { list: [{ vod_play_from: 'demo', vod_play_url: '第4集$episode4' }] },
    { url: 'https://video.example/4.mp4' },
  ];
  const calls = [];
  await verify(endpoint, async (url) => {
    assert.equal(url.origin + url.pathname, endpoint);
    calls.push(Object.fromEntries(url.searchParams));
    return Response.json(replies.shift());
  });
  assert.deepEqual(calls, [
    { do: 'search', key: '心诉', pg: '1', quick: 'false' },
    { do: 'detail', ids: '7' },
    { do: 'player', flag: 'demo', id: 'episode4' },
  ]);
});
