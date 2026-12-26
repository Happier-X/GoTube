import {
  executeSavedSourceScript,
  normalizeScriptSearchResults,
  normalizeScriptSources,
  PublicSourceScriptSummary,
} from '@/lib/source-script';
import type { SearchResult } from '@/lib/types';

import { searchDeadline } from './search-plan';

// Share only identical in-flight work. Resolve permissions before calling
// and apply content filters in each request. Never retain signed links here.
const running = new Map<string, Promise<SearchResult[]>>();

async function run(
  script: PublicSourceScriptSummary,
  query: string
): Promise<SearchResult[]> {
  const config = await executeSavedSourceScript({
    key: script.key,
    hook: 'getSources',
    payload: {},
  });
  const sources = normalizeScriptSources(config.result);
  const batches = await Promise.all(
    sources.map(async (source) => {
      const execution = await executeSavedSourceScript({
        key: script.key,
        hook: 'search',
        payload: { keyword: query, page: 1, sourceId: source.id },
      });
      return normalizeScriptSearchResults({
        scriptKey: script.key,
        scriptName: script.name,
        sourceId: source.id,
        sourceName: source.name,
        result: execution.result,
      });
    })
  );
  return batches.flat();
}

export function searchScript(
  script: PublicSourceScriptSummary,
  query: string,
  special: boolean
) {
  const key = JSON.stringify([
    script.id,
    script.key,
    script.version,
    script.updatedAt,
    query,
    special,
  ]);
  const existing = running.get(key);
  if (existing) return existing;
  const request = searchDeadline(run(script, query)).finally(() => {
    running.delete(key);
  });
  running.set(key, request);
  return request;
}
