/** @jest-environment node */
import type { AdminConfig } from '../admin.types';
import {
  clearConfigCache,
  getAvailableApiSites,
  configSelfCheck,
  setCachedConfig,
} from '../config';
import {
  deleteCachedLiveChannels,
  getCachedLiveChannels,
  refreshLiveChannels,
} from '../live';
import { phoneApi } from '../tvbox';
import { readBox } from '../server/box-http';
import {
  activeLiveSources,
  activeVideoSources,
  findActiveSource,
} from '../tvbox-policy';

jest.mock('@/lib/server/box-http', () => ({
  ...jest.requireActual('@/lib/server/box-http'),
  readBox: jest.fn(),
}));
jest.mock('@/lib/db', () => ({
  db: {
    getUserInfoV2: async () => ({ enabledApis: ['legacy', 'mobile', 'video'] }),
  },
}));

const config = {
  SourceConfig: [
    'legacy',
    'video',
    'mobile',
    'special',
    'off',
    'tb_cms_orphan',
  ].map((key) => ({
    key,
    name: key,
    api: key === 'mobile' ? phoneApi + key : 'https://vod.example/' + key,
    from: 'custom',
    disabled: key === 'off',
  })),
  LiveConfig: ['old-live', 'live', 'disabled-live'].map((key) => ({
    key,
    name: key,
    url: 'https://live.example/' + key,
    from: 'custom',
    disabled: key === 'disabled-live',
  })),
  SpecialSourceApis: ['special'],
  TVBoxSubscriptions: [
    {
      url: 'https://test.example',
      keys: ['video', 'mobile', 'special', 'off', 'live', 'disabled-live'],
      auto: true,
      checked: '2026-01-01',
    },
  ],
} as AdminConfig;

const strict = { ...config, TVBoxOnly: false };
const withOldLive = {
  ...config,
  TVBoxSubscriptions: [
    { ...config.TVBoxSubscriptions![0], keys: ['old-live'] },
  ],
};
it('reloads a previously cached playlist under TVBox network rules after migration', async () => {
  const old = config.LiveConfig![0];
  const migrated = {
    ...old,
    channelNumber: 1,
    tvboxKey: 'tb_live_0123456789abcdefabcd',
  };
  (readBox as jest.Mock).mockResolvedValue({
    text: '#EXTM3U\n#EXTINF:-1,Migrated\nhttps://media.example/new.m3u8',
  });
  try {
    (readBox as jest.Mock).mockResolvedValueOnce({
      text: '#EXTM3U\n#EXTINF:-1,Old\nhttps://media.example/old.m3u8',
    });
    await refreshLiveChannels(old);
    await setCachedConfig({ ...withOldLive, LiveConfig: [migrated] });
    expect((await getCachedLiveChannels(old.key))?.channels[0].url).toBe(
      'https://media.example/new.m3u8'
    );
    await getCachedLiveChannels(old.key);
    expect(readBox).toHaveBeenCalledTimes(2);
  } finally {
    deleteCachedLiveChannels(old.key);
  }
});
it('does not let file reloads replace imported addresses', () => {
  const copy = JSON.parse(JSON.stringify(config));
  copy.ConfigFile = JSON.stringify({
    api_site: { video: { name: 'changed', api: 'https://other.example' } },
    lives: { live: { name: 'changed', url: 'https://other.example' } },
  });
  const next = configSelfCheck(copy);
  expect(next.SourceConfig.find((s) => s.key === 'video')?.api).toBe(
    'https://vod.example/video'
  );
  expect(next.LiveConfig?.find((s) => s.key === 'live')?.url).toBe(
    'https://live.example/live'
  );
});
it('applies identical source restrictions on individual media requests', () => {
  for (const cfg of [strict, config]) {
    for (const s of cfg.SourceConfig) {
      expect(!!findActiveSource(cfg, cfg.SourceConfig, s.key)).toBe(
        activeVideoSources(cfg).includes(s)
      );
    }
    for (const s of cfg.LiveConfig || []) {
      expect(!!findActiveSource(cfg, cfg.LiveConfig, s.key)).toBe(
        activeLiveSources(cfg).includes(s)
      );
    }
  }
});
it('checks subscription membership even when an old playlist was previously cached', async () => {
  const channel = config.LiveConfig![0];
  (readBox as jest.Mock).mockResolvedValue({
    text: '#EXTM3U\n#EXTINF:-1,Test\nhttps://media.example/test.m3u8',
  });
  await setCachedConfig(withOldLive);
  try {
    expect(await refreshLiveChannels(channel)).toBe(1);
    expect((await getCachedLiveChannels(channel.key))?.channelNumber).toBe(1);
    await setCachedConfig(strict);
    expect(await getCachedLiveChannels(channel.key)).toBeNull();
  } finally {
    deleteCachedLiveChannels(channel.key);
  }
});
const keyOf = (s: { key: string }) => s.key;
afterEach(async () => {
  await clearConfigCache();
});

it('uses current subscription membership and leaves existing sources unchanged', () => {
  expect(activeLiveSources(config).map(keyOf)).toEqual(['live']);
  expect(activeLiveSources(strict).map(keyOf)).toEqual(['live']);
  expect(activeVideoSources(strict).map(keyOf)).toEqual([
    'video',
    'mobile',
    'special',
  ]);
  expect(activeVideoSources({ ...strict, TVBoxSubscriptions: [] })).toEqual([]);
  expect(activeVideoSources(config).map(keyOf)).not.toContain('legacy');
});

it('combines TVBox mode with special isolation, user restrictions and phone opt-in', async () => {
  const env = process.env;
  process.env = { ...env, NEXT_PUBLIC_STORAGE_TYPE: 'd1' };
  try {
    await setCachedConfig(strict);
    expect((await getAvailableApiSites()).map(keyOf)).toEqual(['video']);
    expect((await getAvailableApiSites(undefined, true)).map(keyOf)).toEqual([
      'special',
    ]);
    expect((await getAvailableApiSites('member', true)).map(keyOf)).toEqual([]);
    expect(
      (await getAvailableApiSites('member', false, true)).map(keyOf)
    ).toEqual(['video', 'mobile']);
    await setCachedConfig(config);
    expect((await getAvailableApiSites('member')).map(keyOf)).toEqual([
      'video',
    ]);
  } finally {
    process.env = env;
  }
});

it('blocks legacy channels before any provider request', async () => {
  await setCachedConfig(strict);
  expect(await getCachedLiveChannels('old-live')).toBeNull();
});

it('keeps a bound phone plugin behind the existing account and subscription filters', async () => {
  const env = process.env;
  const key = 'tb_jar_0123456789abcdefabcd';
  const source = { ...config.SourceConfig[0], key, api: phoneApi + key };
  const scoped = {
    ...config,
    SourceConfig: [source],
    TVBoxSubscriptions: [{ ...config.TVBoxSubscriptions![0], keys: [key] }],
  };
  process.env = {
    ...env,
    NEXT_PUBLIC_STORAGE_TYPE: 'localstorage',
    TVBOX_RUNTIMES: JSON.stringify({ [key]: 'https://service.example/demo' }),
  };
  try {
    await setCachedConfig(scoped);
    expect(await getAvailableApiSites()).toEqual([]);
    expect((await getAvailableApiSites('member')).map(keyOf)).toEqual([key]);
    process.env.NEXT_PUBLIC_STORAGE_TYPE = 'd1';
    expect(await getAvailableApiSites('member')).toEqual([]);
    process.env.NEXT_PUBLIC_STORAGE_TYPE = 'localstorage';
    await setCachedConfig({ ...scoped, TVBoxSubscriptions: [] });
    expect(await getAvailableApiSites('member')).toEqual([]);
  } finally {
    process.env = env;
  }
});
