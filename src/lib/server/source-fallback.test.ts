import { getConfig } from '@/lib/config';

import { findUsableSource } from './source-fallback';

jest.mock('@/lib/config', () => ({ getConfig: jest.fn() }));
jest.mock('@/lib/tvbox', () => ({ phoneApi: 'https://mobile.tvbox.invalid/' }));

it.each([
  ['HTTPS://VOD.Example:443/API/', 'https://vod.example/API', true],
  ['http://vod.example/api', 'HTTP://VOD.EXAMPLE:80/api/', true],
  ['https://vod.example:8443/api', 'https://vod.example/api', false],
  ['https://vod.example/API', 'https://vod.example/api', false],
  ['invalid/', 'invalid', false],
  ['invalid/', 'invalid/', true],
] as const)('matches retired API %s against %s', async (old, api, match) => {
  (getConfig as jest.Mock).mockResolvedValue({
    SourceConfig: [{ key: 'old', api: old }],
  });
  const site = { key: 'active', name: 'active', api };
  expect(await findUsableSource('old', [site])).toBe(match ? site : undefined);
});
