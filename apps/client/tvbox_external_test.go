//go:build windows

package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestExternalVODScope(t *testing.T) {
	const base, raw = "https://site.example", "https://cdn.example/movie.mp4"
	for _, v := range []libraryPlayback{
		{media: raw, live: true}, {media: raw, private: &libraryAccess{}},
		{media: base + "/movie"}, {media: "http://127.0.0.1:8000/stream"},
		{media: "https://192.168.0.2/movie"}, {media: "https://cdn.example/api/play"},
		{media: "https://user:pass@cdn.example/movie"},
	} {
		v.headers = map[string]string{"Accept": "video/*"}
		if externalVODAllowed(&v, base) {
			t.Fatal("allowed private or non-VOD media")
		}
	}
	for _, headers := range []map[string]string{
		{"Cookie": "bad"}, {"Authorization": "bad", "Accept": "*/*"},
		{"Origin": "bad\r\nX-Other: bad"}, {"User-Agent": "bad\x00"},
		{"Host": "other"}, {"accept": "a", "Accept": "b"},
	} {
		if externalVODAllowed(&libraryPlayback{media: raw, headers: headers}, base) {
			t.Fatal("unsafe headers accepted")
		}
	}
	for _, path := range []string{"player.exe", "C:/player.cmd", "//server/share/player.exe", "//?/C:/player.exe"} {
		if localPlayerPath(path) {
			t.Fatal("non-local executable accepted", path)
		}
	}
}

func TestExternalVODRelay(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	v := &libraryPlayback{media: "https://video.example/a.m3u8?sig=private", title: "第2集", headers: map[string]string{
		"User-Agent": "Player", "Referer": "https://ref.example/", "Origin": "https://ref.example", "Accept": "*/*",
	}}
	if !externalVODAllowed(v, "https://site.example") {
		t.Fatal("public header-bound VOD rejected")
	}
	client := vodHTTP("", true)
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		for k, want := range v.headers {
			if r.Header.Get(k) != want {
				t.Error("missing source header", k)
			}
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("forwarded local credentials")
		}
		switch r.URL.String() {
		case v.media:
			return updateResponse(200, "#EXTM3U\nseg.ts\n"), nil
		case "https://video.example/seg.ts":
			return updateResponse(200, "fragment"), nil
		}
		return nil, errCMS
	})
	var target string
	launch := func(_ tvbox.ExternalPlayer, raw, title string, headers map[string]string) error {
		if headers != nil || title != v.title || !subtitleRelayURL(strings.TrimSuffix(raw, ".m3u8")) || !strings.HasSuffix(raw, ".m3u8") {
			t.Fatal("unexpected external arguments")
		}
		target = raw
		return nil
	}
	if !launchExternalVOD(ctx, tvbox.ExternalPlayer{}, v, client, launch) {
		t.Fatal("launch failed")
	}
	local := &http.Client{Timeout: 3 * time.Second}
	defer local.CloseIdleConnections()
	read := func(raw string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "local")
		req.Header.Set("Cookie", "local")
		resp, err := local.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(err, resp.StatusCode)
		}
		return strings.TrimSpace(string(body))
	}
	leaf, ok := strings.CutPrefix(read(target), "#EXTM3U\n")
	if !ok || strings.Contains(leaf, "://") || read(strings.TrimSuffix(target, "stream.m3u8")+leaf) != "fragment" {
		t.Fatal("manifest or segment failed")
	}
	stop()
	if launchExternalVOD(ctx, tvbox.ExternalPlayer{}, v, client, func(tvbox.ExternalPlayer, string, string, map[string]string) error {
		t.Fatal("launched after cancellation")
		return nil
	}) {
		t.Fatal("accepted stale launch")
	}
}

func TestExternalVODHandoff(t *testing.T) {
	for _, mode := range []string{"failure", "builtin", "back", "cleanup"} {
		t.Run(mode, func(t *testing.T) {
			a := &app{fullscreen: ui.NewSignal(false)}
			v := &libraryPlayback{media: "https://cdn.example/video.mp4", title: "test"}
			if !externalVODAllowed(v, "https://site.example") {
				t.Fatal("direct URL rejected")
			}
			opened := make(chan context.Context, 1)
			var mounts, returns int
			tt := newTestUI(t, func() {
				ui.Column().Children(func() {
					a.externalHandoff(v, func() { returns++ }, func() { mounts++; ui.Text("内置播放") }, func(ctx context.Context) (string, bool) {
						return "mpv", launchExternalVOD(ctx, tvbox.ExternalPlayer{}, v, nil, func(_ tvbox.ExternalPlayer, raw, title string, h map[string]string) error {
							opened <- ctx
							if raw != v.media || title != v.title || h != nil {
								t.Error("changed direct launch")
							}
							if mode == "failure" {
								return errors.New("private details")
							}
							return nil
						})
					})
				})
			}, 480, 480)
			defer tt.Close()
			if mode == "failure" {
				// The pending dialog also contains “改用内置播放器”.
				waitDiscovery(t, tt, "外部播放器启动失败，已切回内置播放器")
				if !tt.HasText("内置播放") || mounts != 1 {
					t.Fatal(tt.Texts())
				}
			} else {
				waitDiscovery(t, tt, "已交给 mpv 播放，外部进度不会同步")
				if mounts != 0 {
					t.Fatal("mounted both players")
				}
				switch mode {
				case "builtin":
					if tt.Click("改用内置播放器") != nil || mounts != 1 {
						t.Fatal(tt.Texts())
					}
				case "back":
					if tt.Click("返回") != nil || returns != 1 || mounts != 0 {
						t.Fatal(tt.Texts())
					}
				case "cleanup":
					tt.Close()
				}
			}
			if (<-opened).Err() == nil {
				t.Fatal("handoff still active")
			}
		})
	}
}

func TestExternalVODManualPicker(t *testing.T) {
	a := &app{}
	pauses := 0
	local := &episodeQuality{pauseLocal: func() { pauses++ }}
	player := tvbox.ExternalPlayer{Name: "mpv", Path: "C:/mpv.exe"}
	opened := make(chan context.Context, 3)
	attempt := 0
	launch := func(ctx context.Context, p tvbox.ExternalPlayer) bool {
		if p.Path != player.Path {
			t.Error("wrong player")
		}
		attempt++
		opened <- ctx
		return attempt > 1
	}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			a.externalPicker(local, func() []tvbox.ExternalPlayer { return []tvbox.ExternalPlayer{player} }, launch)
		})
	}, 540, 480)
	defer tt.Close()
	const choice = "mpv · C:/mpv.exe"
	var previous context.Context
	for i := range 3 {
		if i != 1 {
			if err := tt.Click("外部播放器"); err != nil {
				t.Fatal(err)
			}
			waitDiscovery(t, tt, choice)
		}
		if err := tt.Click(choice); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			waitDiscovery(t, tt, "外部播放器启动失败，继续使用内置播放器")
			if pauses != 0 || (<-opened).Err() == nil {
				t.Fatal("failure paused playback or leaked relay")
			}
			continue
		}
		waitDiscovery(t, tt, "已启动 mpv，离开此页将关闭本机中继")
		ctx := <-opened
		if pauses != i || ctx.Err() != nil || previous != nil && previous.Err() == nil {
			t.Fatal("relay ownership", i, pauses)
		}
		previous = ctx
	}
	tt.Close()
	if previous.Err() == nil {
		t.Fatal("relay survived picker cleanup")
	}
}

func TestExternalVODMissingPlayer(t *testing.T) {
	a := &app{api: &apiClient{base: "https://site.example"}, fullscreen: ui.NewSignal(false)}
	p := settings{VODExternal: tvbox.CustomPlayerID, VODPlayerPath: "relative.exe"}
	v := &libraryPlayback{media: "https://cdn.example/one.mp4", headers: map[string]string{"Accept": "*/*"}}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() { a.defaultPlayer(p, v, func() {}, func() { ui.Text("内置播放器已挂载") }) })
	}, 480, 480)
	defer tt.Close()
	// HasText uses substring matching. The pending button also says 改用内置播放器.
	waitDiscovery(t, tt, "内置播放器已挂载")
	if !tt.HasText("外部播放器启动失败，已切回内置播放器") {
		t.Fatal(tt.Texts())
	}
}
