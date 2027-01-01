// Adapted from MyDouyin ce63a428cf4f internal/media/proxy.go (Apache-2.0).
// GoTube uses its public HTTPS transport and a separate route per player.
package main

import (
	"context"
	"net/http"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mediarelay"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo/ui"
)

func (a *app) playHeaderMedia(video *libraryPlayback, prefs settings, chrome androidPlayback) {
	a.playHeaderMediaAt(video, prefs, chrome, 0, nil, func(videoState) {})
}

func (a *app) playHeaderMediaAt(video *libraryPlayback, prefs settings, chrome androidPlayback, position int64, pick func(), save func(videoState)) {
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	proxy := prefs.VODProxy
	if video.live {
		proxy = ""
	}
	client := vodHTTP(proxy, true)
	ui.OnCleanup(client.CloseIdleConnections)
	source, err := openLiveRelay(life, client, video.media, video.headers)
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

func openLiveRelay(ctx context.Context, client *http.Client, source string, headers map[string]string) (string, error) {
	if !cmsMediaURL(source) {
		return "", errCMS
	}
	route := mediarelay.New(client, source, mergeHeaderMaps(nil, headers), cmsMediaURL)
	base, err := media.ServeLocal(ctx, client, "live", route.Serve)
	if err != nil {
		return "", err
	}
	return base + route.Root(), nil
}
