import type { AdminConfig } from './admin.types';

// A retained source key or TVBox prefix alone never grants access.
export function subscriptionKeys(config: AdminConfig) {
  return new Set((config.TVBoxSubscriptions || []).flatMap((sub) => sub.keys));
}

function enabled<T extends { key: string; disabled?: boolean }>(
  config: AdminConfig,
  sources: T[]
) {
  const keys = subscriptionKeys(config);
  return sources.filter((s) => !s.disabled && keys.has(s.key));
}

export function activeVideoSources(config: AdminConfig) {
  return enabled(config, config.SourceConfig || []);
}

export function activeLiveSources(config: AdminConfig) {
  return enabled(config, config.LiveConfig || []);
}

// Media segments request just one key. Avoid allocating a full filtered source
// list and subscription index for every chunk.
export function findActiveSource<T extends { key: string; disabled?: boolean }>(
  config: AdminConfig,
  sources: T[] | undefined,
  key: string | null
) {
  if (!key) return undefined;
  const source = sources?.find((s) => s.key === key);
  if (!source || source.disabled) return undefined;
  if (!config.TVBoxSubscriptions?.some((sub) => sub.keys.includes(key))) return undefined;
  return source;
}
