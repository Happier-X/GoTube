import { useEffect, useRef, useState } from 'react';

import { episodeProbeUrl, probeTimeoutMs } from '@/lib/source-probe';
import type { SearchResult } from '@/lib/types';
import { getVideoResolutionFromM3u8, SpeedTestError } from '@/lib/utils';
import type { SpeedTestErrorType } from '@/lib/utils';

export type VideoInfo = Awaited<ReturnType<typeof getVideoResolutionFromM3u8>> & {
  hasError?: boolean;
  errorType?: SpeedTestErrorType;
};

const keyOf = (source: SearchResult) => `${source.source}-${source.id}`;

// 流式搜索会不断补入候选。整个面板共用三个测速名额，不随每批结果另开一组。
export function useSourceProbes(
  open: boolean,
  enabled: boolean,
  episodeIndex: number,
  sources: SearchResult[],
  preset?: Map<string, VideoInfo>
) {
  const [videoInfoMap, setVideoInfoMap] = useState(() => new Map(preset));
  const [retestingSources, setRetestingSources] = useState(new Set<string>());
  const [isRetestingAll, setRetestingAll] = useState(false);
  const running = useRef(new Map<string, AbortController>());
  const [loadedEpisode, setLoadedEpisode] = useState(episodeIndex);

  useEffect(() => {
    setLoadedEpisode(episodeIndex);
    setVideoInfoMap(new Map(preset));
  }, [episodeIndex, preset]);

  useEffect(() => {
    const active = running.current;
    setRetestingSources(new Set());
    setRetestingAll(false);
    return () => {
      active.forEach(controller => controller.abort());
      active.clear();
    };
  }, [open, episodeIndex]);

  const pending = open && loadedEpisode === episodeIndex ? sources.filter(source => {
    const key = keyOf(source);
    return source.episodes?.[episodeIndex] && (
      retestingSources.has(key) || ((enabled || isRetestingAll) && !videoInfoMap.has(key))
    );
  }) : [];

  useEffect(() => {
    if (!pending.length && isRetestingAll) setRetestingAll(false);
    const active = running.current;
    for (const source of pending) {
      if (active.size >= 3) break;
      const key = keyOf(source);
      if (active.has(key)) continue;
      const url = episodeProbeUrl(source, episodeIndex);
      if (!url) continue;
      const controller = new AbortController();
      active.set(key, controller);
      const complete = (info: VideoInfo) => {
        if (controller.signal.aborted) return;
        active.delete(key);
        setVideoInfoMap(previous => new Map(previous).set(key, info));
        setRetestingSources(previous => {
          if (!previous.has(key)) return previous;
          const next = new Set(previous);
          next.delete(key);
          return next;
        });
      };
      getVideoResolutionFromM3u8(url, probeTimeoutMs(), controller.signal).then(complete, error => {
        complete({
          quality: '错误', loadSpeed: '未知', pingTime: 0, bitrate: '未知', hasError: true,
          errorType: error instanceof SpeedTestError ? error.type : 'unreachable',
        });
      });
    }
  }, [pending, episodeIndex, isRetestingAll]);

  return {
    videoInfoMap,
    retestingSources,
    isRetestingAll,
    isInitialTesting: enabled && pending.length > 0 && !retestingSources.size && !isRetestingAll,
    initialTestingCompleted: !pending.length && videoInfoMap.size > 0,
    retestAllSources() {
      setVideoInfoMap(new Map());
      setRetestingAll(true);
    },
    retestSource(source: SearchResult) {
      if (!source.episodes?.[episodeIndex]) return;
      setRetestingSources(previous => new Set(previous).add(keyOf(source)));
    },
  };
}
