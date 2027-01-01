package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestDriveCompanionTargets(t *testing.T) {
	for _, home := range driveHomes {
		raw := home.link + "s/share_1?pwd=a2b3&passcode=ABC&redirect=https://another.example#unrelated"
		share, ok := parseDriveShare(raw)
		if !ok || share.provider != home.provider || share.link != home.link+"s/share_1?passcode=ABC&pwd=a2b3" || strings.Contains(share.Error(), "share_1") {
			t.Fatal(home.provider)
		}
	}
	for _, invalid := range []string{"https://pan.baidu.com.example/s/fake", "https://user@115.com/s/fake", "http://pan.baidu.com/s/id", "https://115.com:444/s/abc", "https://pan.baidu.com/s/../id", "https://115.com/s/a%2fb", "https://pan.baidu.com/s/a?" + strings.Repeat("q", 8192)} {
		if _, ok := parseDriveShare(invalid); ok {
			t.Error("accepted invalid target")
		}
	}
	for flag, want := range map[string]string{"夸父#1": "夸克网盘", "优汐": "UC 网盘", "阿狸": "阿里云盘", "嘟嘟": "百度网盘", "115": "115 网盘", "线路115": "", "线路": ""} {
		target, ok := driveHomeForLine(flag)
		if target.provider != want || ok != (want != "") {
			t.Error(flag, target.provider)
		}
	}
}

func TestDriveCompanionInput(t *testing.T) {
	address := ui.NewSignal("https://pan.baidu.com/s/private?pwd=1234&other=ignore")
	var chosen driveShare
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			driveShareInput(address, func(d driveShare) { ui.Button("打开" + d.provider).OnClick(func() { chosen = d }) })
		})
	}, 390, 844)
	defer tt.Close()
	if tt.HasText("打开百度网盘") || tt.Click("识别分享链接") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if address.Peek() != "" || chosen.link != "" || tt.Click("打开百度网盘") != nil || chosen.link != "https://pan.baidu.com/s/private?pwd=1234" {
		t.Fatal("manual action required")
	}
	if tt.Click("清除分享") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if tt.HasText("打开百度网盘") {
		t.Error("stale target")
	}
	address.Set("https://example.org/s/untrusted")
	if tt.Click("识别分享链接") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("未识别到支持的网盘分享链接，请检查域名和分享路径") {
		t.Fatal(tt.Texts())
	}
}

func TestVODDriveRecovery(t *testing.T) {
	const share = "https://pan.quark.cn/s/shareID?pwd=abcd&ignore=secret"
	const direct = "https://cdn.example/file.mp4"
	for _, tc := range []struct {
		name, input                   string
		t4, parser, backup, candidate bool
	}{
		{name: "CMS", input: share}, {name: "CMS backup", input: share, backup: true},
		{name: "T4", input: "id", t4: true}, {name: "T4 mixed", input: "id", t4: true, candidate: true},
		{name: "T4 mixed parser", input: "id", t4: true, candidate: true, parser: true},
		{name: "parser", input: "https://page.example/watch", parser: true},
		{name: "parser backup", input: "https://page.example/watch", parser: true, backup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p := testVOD(t, func(req *http.Request) string {
				calls++
				if strings.Contains(req.URL.String(), "shareID") || strings.Contains(req.URL.String(), "abcd") {
					t.Fatal("share submitted to parser")
				}
				if tc.t4 && req.URL.Host == "t4.example" {
					if tc.parser {
						return `{"parse":1,"url":["` + share + `",{"name":"HD","url":"https://page.example/watch"}]}`
					}
					if tc.candidate {
						return `{"url":["` + share + `","` + direct + `"]}`
					}
					return `{"data":{"jx":1,"url":"` + share + `"}}`
				}
				if tc.parser && req.URL.Host == "parse.example" {
					if tc.t4 {
						if req.URL.Query().Get("url") != "https://page.example/watch" {
							t.Fatal("wrong parser input")
						}
						return `{"url":"` + direct + `"}`
					}
					return `{"data":{"url":"` + share + `"}}`
				}
				t.Fatal(req.URL.Host)
				return ""
			})
			site := tvbox.Site{Type: tvbox.SiteCMSJSON, API: "https://cms.example/api"}
			if tc.t4 {
				site.Type = tvbox.SiteT4
				site.API = "https://t4.example/api"
			}
			sel := &vodSelection{cfg: &tvbox.LoadedConfig{Parses: []tvbox.ParseRule{{Type: 1, URL: "https://parse.example/p"}}}}
			ep := tvbox.Episode{Name: "正片", URL: tc.input}
			d := &tvbox.VodDetail{Vod: tvbox.Vod{ID: "1"}, Routes: []tvbox.PlayRoute{{Flag: "a", Episodes: []tvbox.Episode{ep}}}}
			if tc.backup {
				d.Routes = append(d.Routes, tvbox.PlayRoute{Flag: "b", Episodes: []tvbox.Episode{{Name: "正片", URL: direct}}})
			}
			film := &vodFilm{hit: vodHit{source: vodSource{sel: sel, page: vodPage{site: site}}}, detail: d}
			session := newVODRecovery(tvbox.State{}, film, "a", ep, true)
			video, err := session.next(t.Context(), p, "https://site.example")
			if tc.backup || tc.candidate {
				if err != nil || video.media != direct {
					t.Fatal(video, err)
				}
				video, err = session.next(t.Context(), p, "https://site.example")
			}
			var fallback driveShare
			if video != nil || !errors.As(err, &fallback) || fallback.link != "https://pan.quark.cn/s/shareID?pwd=abcd" || strings.Contains(err.Error(), "shareID") || strings.Contains(err.Error(), "abcd") {
				t.Fatal(err)
			}
			wantCalls := 0
			if tc.t4 {
				wantCalls++
			}
			if tc.parser {
				wantCalls++
			}
			if calls != wantCalls {
				t.Fatal(calls)
			}
		})
	}
}

func TestVODDriveRouteLogin(t *testing.T) {
	d := &tvbox.VodDetail{Routes: []tvbox.PlayRoute{{Flag: "夸父"}, {Flag: "嘟嘟"}}}
	route := ui.NewSignal(0)
	changes := 0
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			vodEpisodes(d, ui.NewSignal(false), route, func() { changes++ }, func(home driveShare) {
				ui.Text(home.provider)
			}, func(string, tvbox.Episode) { t.Fatal("unexpected playback") })
		})
	}, 390, 844)
	defer tt.Close()
	if !tt.HasText("夸克网盘") || tt.HasText("百度网盘") || tt.Click("嘟嘟") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if changes != 1 || route.Peek() != 1 || tt.HasText("夸克网盘") || !tt.HasText("百度网盘") {
		t.Fatal(tt.Texts())
	}
}

func TestVODDriveTimeoutAndCancel(t *testing.T) {
	d, _ := parseDriveShare("https://drive.uc.cn/s/demo")
	r := &vodRecovery{share: d}
	ctx, stop := context.WithTimeout(t.Context(), 0)
	defer stop()
	if _, err := r.next(ctx, vodProfile{}, ""); err != d {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := r.next(ctx, vodProfile{}, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDriveFilePlayback(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "private.mp4")
	if err := os.WriteFile(path, []byte("0123456789"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	target, err := serveDriveFile(ctx, "", path)
	if err != nil || strings.Contains(target, "private") {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second}
	defer client.CloseIdleConnections()
	read := func(url, origin string, status int) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Range", "bytes=3-6")
		req.Header.Set("Origin", origin)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status || status == 206 && (string(data) != "3456" || res.Header.Get("Content-Type") != "video/mp4") {
			t.Fatal(res.StatusCode, err)
		}
	}
	read(target, "http://mygo.localhost", 206)
	read(target, "https://other.example", 404)
	read(target+"/other", "http://mygo.localhost", 404)
	if _, err = serveDriveFile(ctx, "", filepath.Join(dir, "bad.txt")); err == nil {
		t.Error("accepted non-video")
	}
	cancel()
}
