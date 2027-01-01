package main

import (
	"context"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mediarelay"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
)

// Keep FLV out of the common direct-file predicate: live FLV still needs
// a streaming reader, while on-demand files have a finite seek timeline.
func flvVOD(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".flv")
}

func progressiveVOD(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (isDirectVideoFile(u.Path) || strings.HasSuffix(strings.ToLower(u.Path), ".flv"))
}

func openVODRelay(ctx context.Context, client *http.Client, source string, headers map[string]string, filterAds bool) (string, error) {
	if !cmsMediaURL(source) {
		return "", errCMS
	}
	if !progressiveVOD(source) || dashManifest(source) || isPlaylist(source) {
		return openPlaybackRelay(ctx, client, source, headers, filterAds)
	}
	client = mediarelay.CachedVODClient(ctx, client, source)
	if runtime.GOOS == "windows" && mp4VOD(source) {
		// Preserve a recognizable extension for Media Foundation without
		// exposing the signed URL or bypassing the session's transport.
		route := mediarelay.New(client, source, mergeHeaderMaps(nil, headers), cmsMediaURL)
		base, err := media.ServeLocal(ctx, client, "live", func(w http.ResponseWriter, r *http.Request, leaf string) {
			if leaf != "stream.mp4" {
				http.NotFound(w, r)
				return
			}
			route.Serve(w, r, route.Root())
		})
		if err != nil {
			return "", err
		}
		return base + "stream.mp4", nil
	}
	if runtime.GOOS != "windows" || !flvVOD(source) {
		return openPlaybackRelay(ctx, client, source, headers, false)
	}
	route := mediarelay.New(client, source, mergeHeaderMaps(nil, headers), cmsMediaURL)
	// Both the foreground and preloading path run on the UI thread. Defer
	// network I/O to the first loopback request. Retry failed probes on reload.
	const root = "stream.m3u8"
	var mu sync.Mutex
	var handle func(http.ResponseWriter, *http.Request, string)
	serve := func(w http.ResponseWriter, r *http.Request, leaf string) {
		mu.Lock()
		if handle == nil && leaf == root && ctx.Err() == nil && r.Context().Err() == nil {
			h, err := route.OpenFLV(ctx)
			if err == nil {
				handle = h
			}
		}
		h := handle
		mu.Unlock()
		if h == nil {
			if leaf != root {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		h(w, r, leaf)
	}
	base, err := media.ServeLocal(ctx, client, "live", serve)
	if err != nil {
		return "", err
	}
	return base + root, nil
}

func mp4VOD(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	path := strings.ToLower(u.Path)
	return strings.HasSuffix(path, ".mp4") || strings.HasSuffix(path, ".m4v")
}
