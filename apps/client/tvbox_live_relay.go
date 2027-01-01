// Adapted from MyDouyin ce63a428cf4f internal/media/proxy.go (Apache-2.0).
// GoTube uses its public HTTPS transport and a separate route per player.
package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mediarelay"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo/ui"
)

func (a *app) playHeaderMedia(video *libraryPlayback, prefs settings, chrome androidPlayback) {
	a.playHeaderMediaAt(video, prefs, chrome, 0, nil, func(videoState) {})
}

// Ordinary manifests and seekable files keep their existing player. IPTV
// endpoints without an extension must be classified by their first bytes.
func probeBroadcast(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && !isPlaylist(raw) && !dashManifest(raw) && !isDirectVideoFile(u.Path)
}

func openBroadcast(ctx context.Context, client *http.Client, video *libraryPlayback) (string, error) {
	if !video.live || !cmsMediaURL(video.media) {
		return "", errCMS
	}
	route := mediarelay.New(client, video.media, mergeHeaderMaps(nil, video.headers), cmsMediaURL)
	root, serve, err := route.OpenBroadcast(ctx)
	if err != nil {
		return "", err
	}
	base, err := media.ServeLocal(ctx, client, "live", serve)
	if err != nil {
		return "", err
	}
	return base + root, nil
}

func (a *app) playBroadcast(video *libraryPlayback, prefs settings, chrome androidPlayback) {
	attempt := ui.NewSignal(0)
	chrome.liveRetry = func() { attempt.Set(attempt.Peek() + 1) }
	ui.Dynamic(func() {
		attempt.Get()
		life, stop := context.WithCancel(context.Background())
		client := playbackHTTP(prefs.liveProxy(), true, true)
		ui.OnCleanup(func() { stop(); client.CloseIdleConnections() })
		source := ui.NewSignal("")
		failed := ui.NewSignal(false)
		view := ui.Current()
		go func() {
			raw, err := openBroadcast(life, client, video)
			view.Post(func() {
				if life.Err() != nil {
					return
				}
				if err != nil {
					stop()
					failed.Set(true)
					if chrome.liveFailed != nil {
						chrome.liveFailed()
					}
					return
				}
				source.Set(raw)
			})
		}()
		ui.Dynamic(func() {
			if raw := source.Get(); raw != "" {
				a.playResolvedMedia(raw, 0, prefs, true, nil, chrome, func(videoState) {})
			} else if failed.Get() {
				ui.Text("直播连接失败，请重试或换线。").Style(dangerStyle)
				ui.Button("重试播放").Style(touchStyle).OnClick(chrome.liveRetry)
			} else {
				ui.Text("正在连接直播源…").Style(mutedStyle)
			}
		})
	})
}

func (a *app) playHeaderMediaAt(video *libraryPlayback, prefs settings, chrome androidPlayback, position int64, pick func(), save func(videoState)) {
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	proxy := prefs.VODProxy
	if video.live {
		proxy = prefs.liveProxy()
	}
	client := playbackHTTP(proxy, true, video.live)
	if scope := video.dpScope; scope != nil {
		scoped := *scope
		scoped.base = client.Transport
		client.Transport = scoped
	}
	ui.OnCleanup(client.CloseIdleConnections)
	open := openVODRelay
	if video.live {
		open = openPlaybackRelay
	}
	source, err := open(life, client, video.media, video.headers, filterVODAds(video, prefs))
	if err != nil {
		ui.Text("无法启动本机播放中继，请返回目录重试").Style(dangerStyle)
		if chrome.liveFailed != nil {
			ui.Current().Post(chrome.liveFailed)
		}
		if chrome.recovery != nil {
			ui.Current().Post(func() { chrome.recovery.fail("无法启动本机播放中继", a.playbackActive()) })
		}
		return
	}
	// The original URL passed platformMediaURLProblem before this view opened.
	if !video.live && mkvCandidate(video.media) {
		a.mkvPlayerWithClient(source, position, prefs, pick, chrome, save, localVideoClient)
		return
	}
	a.playResolvedMedia(source, position, prefs, video.live, pick, chrome, save)
}

func dashManifest(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if strings.HasSuffix(strings.ToLower(u.Path), ".mpd") {
		return true
	}
	for _, field := range strings.Split(u.RawQuery, "&") {
		if strings.HasSuffix(strings.ToLower(field), ".mpd") {
			return true
		}
	}
	return false
}

func openLiveRelay(ctx context.Context, client *http.Client, source string, headers map[string]string) (string, error) {
	return openPlaybackRelay(ctx, client, source, headers, false)
}

func openPlaybackRelay(ctx context.Context, client *http.Client, source string, headers map[string]string, filterAds bool) (string, error) {
	if !cmsMediaURL(source) {
		return "", errCMS
	}
	route := mediarelay.New(client, source, mergeHeaderMaps(nil, headers), cmsMediaURL)
	serve, root := route.Serve, route.Root()
	if dashManifest(source) {
		serve, root = route.ServeDASH, "stream.mpd"
	} else if filterAds {
		route.FilterVODAds = true
	}
	base, err := media.ServeLocal(ctx, client, "live", serve)
	if err != nil {
		return "", err
	}
	return base + root, nil
}
