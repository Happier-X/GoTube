'use client';

import { ArrowLeft, Loader2 } from 'lucide-react';
import { useRouter, useSearchParams } from 'next/navigation';
import { Suspense, useEffect, useRef, useState } from 'react';

import { savePlayRecord } from '@/lib/db.client';
import type { ShortDramaDetail, ShortDramaPlayback } from '@/lib/short-drama/types';

function ShortDramaPlayerClient() {
  const router = useRouter();
  const searchParams = useSearchParams();
  const provider = searchParams.get('provider') || 'dongpian';
  const id = searchParams.get('id') || '';
  const token = searchParams.get('token') || '';
  const episode = searchParams.get('episode') || '1';
  const title = searchParams.get('title') || '短剧播放';

  const videoRef = useRef<HTMLVideoElement>(null);
  const [playback, setPlayback] = useState<ShortDramaPlayback | null>(null);
  const [detail, setDetail] = useState<ShortDramaDetail | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [reloadKey, setReloadKey] = useState(0);
  const lastSaveRef = useRef(0);
  const episodeNumber = Number(episode) || 1;

  useEffect(() => {
    let cancelled = false;
    if (!id) return;
    const params = new URLSearchParams({ action: 'detail', provider, id });
    fetch(`/api/short-drama?${params.toString()}`)
      .then((response) => response.json())
      .then((result) => {
        if (!cancelled && result?.code === 200) setDetail(result.data);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [provider, id]);

  const episodeIndex = detail
    ? detail.episodes.findIndex((item) => item.number === episodeNumber)
    : -1;
  const previousEpisode =
    detail && episodeIndex > 0 ? detail.episodes[episodeIndex - 1] : undefined;
  const nextEpisode =
    detail && episodeIndex >= 0 && episodeIndex < detail.episodes.length - 1
      ? detail.episodes[episodeIndex + 1]
      : undefined;

  const goToEpisode = (target?: { token?: string; number: number }) => {
    if (!target?.token) return;
    const params = new URLSearchParams({
      provider,
      id,
      token: target.token,
      episode: String(target.number),
      title,
    });
    router.replace(`/short-drama/play?${params.toString()}`);
  };

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError('');
    setPlayback(null);

    if (!token) {
      setError('缺少分集播放标识');
      setLoading(false);
      return;
    }

    const params = new URLSearchParams({
      action: 'playback',
      provider,
      id,
      token,
    });
    fetch(`/api/short-drama?${params.toString()}`)
      .then((response) => response.json())
      .then((result) => {
        if (cancelled) return;
        if (result?.code !== 200) throw new Error(result?.error || '播放地址解析失败');
        setPlayback(result.data);
        setLoading(false);
      })
      .catch((reason) => {
        if (cancelled) return;
        setError(reason instanceof Error ? reason.message : '播放地址解析失败');
        setLoading(false);
      });

    return () => {
      cancelled = true;
    };
  }, [provider, id, token, reloadKey]);

  useEffect(() => {
    const video = videoRef.current;
    if (!video || !playback?.url) return;

    let cancelled = false;
    let hls: { destroy: () => void } | null = null;

    if (playback.kind === 'm3u8') {
      if (video.canPlayType('application/vnd.apple.mpegurl')) {
        video.src = playback.url;
        void video.play().catch(() => undefined);
      } else {
        void (async () => {
          try {
            const { default: Hls } = await import('hls.js');
            if (cancelled) return;
            if (!Hls.isSupported()) {
              video.src = playback.url;
              return;
            }
            const instance = new Hls({ enableWorker: true });
            hls = instance;
            instance.loadSource(playback.url);
            instance.attachMedia(video);
            instance.on(Hls.Events.MANIFEST_PARSED, () => {
              void video.play().catch(() => undefined);
            });
            instance.on(Hls.Events.ERROR, (_event, data) => {
              if (data?.fatal) setError('视频加载失败，请重试');
            });
          } catch {
            if (!cancelled) setError('视频加载失败，请重试');
          }
        })();
      }
    } else {
      video.src = playback.url;
      void video.play().catch(() => undefined);
    }

    return () => {
      cancelled = true;
      hls?.destroy();
    };
  }, [playback]);

  const saveProgress = (force = false) => {
    const video = videoRef.current;
    if (!video) return;
    const currentTime = video.currentTime || 0;
    const duration = Number.isFinite(video.duration) ? video.duration : 0;
    if (!(currentTime > 1)) return;
    const now = Date.now();
    if (!force && now - lastSaveRef.current < 4000) return;
    lastSaveRef.current = now;
    const displayTitle = detail?.title || title;
    void savePlayRecord('short-drama', `${provider}:${id}`, {
      title: displayTitle,
      source_name:
        provider === 'dongpian'
          ? '懂片帝短剧'
          : provider === 'fanqie'
            ? '番茄短剧'
            : '红果短剧',
      cover: detail?.cover || '',
      year: '',
      index: episodeNumber,
      total_episodes: detail?.episodes.length || detail?.episodeCount || 0,
      play_time: currentTime,
      total_time: duration,
      save_time: Date.now(),
      search_title: displayTitle,
    }).catch(() => undefined);
  };

  const retry = () => {
    setReloadKey((value) => value + 1);
  };

  return (
    <div className='short-drama-player-page'>
      <header className='short-drama-player-head'>
        <button type='button' className='cinema-detail-back' onClick={() => router.back()}>
          <ArrowLeft size={18} aria-hidden='true' />
          返回
        </button>
        <div className='short-drama-player-meta'>
          <span className='short-drama-player-title' title={title}>
            {title}
          </span>
          <span className='short-drama-player-ep'>第 {episode} 集</span>
          {playback?.label ? (
            <span className='short-drama-player-ep'>{playback.label}</span>
          ) : null}
        </div>
        <div className='short-drama-player-nav'>
          <button
            type='button'
            disabled={!previousEpisode}
            onClick={() => goToEpisode(previousEpisode)}
          >
            上一集
          </button>
          <button
            type='button'
            disabled={!nextEpisode}
            onClick={() => goToEpisode(nextEpisode)}
          >
            下一集
          </button>
        </div>
      </header>

      <main className='short-drama-player-stage'>
        {loading ? (
          <div className='short-drama-player-status' role='status'>
            <Loader2 size={22} className='animate-spin' aria-hidden='true' />
            正在解析播放线路…
          </div>
        ) : error ? (
          <div className='short-drama-player-status' role='alert'>
            <span>{error}</span>
            <button type='button' onClick={retry}>
              重试
            </button>
          </div>
        ) : playback ? (
          <video
            ref={videoRef}
            className='short-drama-video'
            controls
            autoPlay
            playsInline
            onTimeUpdate={() => saveProgress()}
            onPause={() => saveProgress(true)}
            onEnded={() => {
              saveProgress(true);
              goToEpisode(nextEpisode);
            }}
            onError={() => setError('视频加载失败，请重试')}
          />
        ) : null}
      </main>
    </div>
  );
}

export default function ShortDramaPlayPage() {
  return (
    <Suspense>
      <ShortDramaPlayerClient />
    </Suspense>
  );
}
