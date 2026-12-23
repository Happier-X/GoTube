import { mkdir } from 'node:fs/promises';
import path from 'node:path';
import type {
  Client,
  Episode,
  RankItem,
  Series,
  SeriesSummary,
} from 'openhongguo';

import type {
  ShortDramaDetail,
  ShortDramaEpisode,
  ShortDramaFilterRow,
  ShortDramaItem,
  ShortDramaPage,
} from './types';

const PROFILE_PATH =
  process.env.HONGGUO_PROFILE_PATH ||
  path.join(process.cwd(), '.data', 'short-drama', 'hongguo-device.json');

let clientPromise: Promise<Client> | null = null;

const getClient = async (): Promise<Client> => {
  if (!clientPromise) {
    clientPromise = (async () => {
      await mkdir(path.dirname(PROFILE_PATH), { recursive: true }).catch(() => undefined);
      const { createClient } = await import('openhongguo');
      return createClient({
        profile: PROFILE_PATH,
        timeoutMs: 20000,
        signerUrl: process.env.HONGGUO_SIGNER_URL || undefined,
        signerToken: process.env.HONGGUO_SIGNER_TOKEN || undefined,
        log:
          process.env.HONGGUO_DEBUG === '1'
            ? (line: string) => process.stdout.write(`[hongguo] ${line}\n`)
            : undefined,
      });
    })().catch((error) => {
      clientPromise = null;
      throw error;
    });
  }
  return clientPromise;
};

const formatHeat = (heat?: number) => {
  if (!heat || heat <= 0) return undefined;
  if (heat >= 10000) return `红果热度 ${Math.round(heat / 10000)}万`;
  return `红果热度 ${heat}`;
};

const mapSeriesSummary = (item: SeriesSummary): ShortDramaItem => ({
  id: String(item.id),
  provider: 'hongguo',
  title: item.title || '未命名短剧',
  cover: item.cover_url || undefined,
  description: item.description || undefined,
  episodeCount: item.episode_count || undefined,
  subtitle:
    (item.episode_count ? `全 ${item.episode_count} 集` : undefined) ||
    item.category ||
    undefined,
  author: item.author || undefined,
  category: item.category || undefined,
});

const mapSeries = (series: Series): ShortDramaItem => ({
  ...mapSeriesSummary(series),
  description: series.description || undefined,
  tags: [
    ...(Array.isArray(series.subtitles) ? series.subtitles : []),
    series.category,
  ].filter((value): value is string => Boolean(value)),
  subtitle:
    [
      series.right_text,
      ...(Array.isArray(series.subtitles) ? series.subtitles : []),
      formatHeat(series.heat),
    ]
      .filter((value): value is string => Boolean(value))
      .filter((value, index, list) => list.indexOf(value) === index)
      .slice(0, 2)
      .join(' · ') || undefined,
  score: formatHeat(series.heat),
});

const mapEpisode = (episode: Episode): ShortDramaEpisode => ({
  id: String(episode.id),
  number: episode.number,
  title: episode.title || `第 ${episode.number} 集`,
  cover: episode.cover_url || undefined,
  playable: episode.playable,
});

const mapRankItem = (item: RankItem): ShortDramaItem => ({
  id: String(item.series_id || ''),
  provider: 'hongguo',
  title: item.title || '未命名短剧',
  cover: item.cover_url || undefined,
  episodeCount: item.episode_count || undefined,
  subtitle:
    [item.position ? `第 ${item.position} 名` : undefined, item.score, item.actor]
      .filter(Boolean)
      .join(' · ') || undefined,
  score: item.score || undefined,
  author: item.actor || undefined,
});

export const feed = async (cursor?: string): Promise<ShortDramaPage> => {
  const client = await getClient();
  const page = await client.discover({ cursor });
  return {
    items: page.items.map(mapSeriesSummary).filter((item) => item.id),
    hasMore: Boolean(page.has_more),
    cursor: page.cursor || undefined,
  };
};

export const rank = async (params: {
  content?: string;
  board?: string;
  cursor?: string;
}): Promise<ShortDramaPage> => {
  const client = await getClient();
  const page = await client.shortRank({
    content: params.content || undefined,
    board: params.board || undefined,
    cursor: params.cursor || undefined,
  });
  return {
    items: page.items.map(mapRankItem).filter((item) => item.id),
    hasMore: Boolean(page.has_more),
    cursor: page.cursor || undefined,
  };
};

export const filterPanel = async (genre?: string): Promise<ShortDramaFilterRow[]> => {
  const client = await getClient();
  const rows = await client.shortFilterPanel(genre);
  return rows.map((row) => ({
    key: row.key,
    name: row.name,
    options: row.options.map((option) => ({
      name: option.name,
      value: option.value,
    })),
  }));
};

export const filter = async (
  selections: Record<string, string[]>,
  cursor?: string
): Promise<ShortDramaPage> => {
  const client = await getClient();
  const page = await client.shortFilter({ selections, cursor });
  return {
    items: page.items.map(mapSeriesSummary).filter((item) => item.id),
    hasMore: Boolean(page.has_more),
    cursor: page.cursor || undefined,
  };
};

export const search = async (query: string, cursor?: string): Promise<ShortDramaPage> => {
  const client = await getClient();
  const page = await client.search(query, { cursor });
  return {
    items: page.items.map(mapSeriesSummary).filter((item) => item.id),
    hasMore: Boolean(page.has_more),
    cursor: page.cursor || undefined,
  };
};

export const detail = async (id: string): Promise<ShortDramaDetail> => {
  const client = await getClient();
  const [series, episodesPage, recommend] = await Promise.all([
    client.getSeries(id),
    client.listEpisodes(id, {}).catch(() => ({ items: [] as Episode[] })),
    client.seriesRecommend(id).catch(() => null),
  ]);
  return {
    ...mapSeries(series),
    episodes: (episodesPage.items || []).map(mapEpisode),
    related: (recommend?.items || [])
      .map(mapSeriesSummary)
      .filter((item) => item.id && item.id !== id)
      .slice(0, 12),
  };
};
