export type ShortDramaProvider = 'hongguo' | 'fanqie' | 'dongpian';

export interface ShortDramaItem {
  id: string;
  provider: ShortDramaProvider;
  title: string;
  cover?: string;
  description?: string;
  episodeCount?: number;
  subtitle?: string;
  score?: string;
  author?: string;
  category?: string;
  tags?: string[];
}

export interface ShortDramaEpisode {
  id: string;
  number: number;
  title?: string;
  cover?: string;
  playable?: boolean;
  token?: string;
}

export interface ShortDramaDetail extends ShortDramaItem {
  episodes: ShortDramaEpisode[];
  related: ShortDramaItem[];
}

export interface ShortDramaFilterOption {
  name: string;
  value: string;
}

export interface ShortDramaFilterRow {
  key: string;
  name: string;
  options: ShortDramaFilterOption[];
}

export interface ShortDramaPage {
  items: ShortDramaItem[];
  hasMore: boolean;
  cursor?: string;
  nextOffset?: number;
}

export interface ShortDramaPlayback {
  url: string;
  kind: 'mp4' | 'm3u8' | string;
  providerId?: string;
  label?: string;
  headers?: Record<string, string>;
  variantId?: string;
}
