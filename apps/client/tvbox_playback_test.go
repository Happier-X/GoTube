package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/aisub"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODTranscodeRecovery(t *testing.T) {
	d := watchFilm()
	routes := d.detail.Routes
	routes[0].Flag = "夸克原画#2"
	ep := routes[0].Episodes[1]
	for _, flag := range []string{"UC转码#2", "夸克转码#1", "夸克智#2"} {
		routes = append(routes, tvbox.PlayRoute{Flag: flag, Episodes: []tvbox.Episode{{Name: "[1.2 GB] 星河.S01E02 (1).mkv【高清】", URL: "backup"}}})
	}
	d.detail.Routes = routes
	r := newVODRecovery(tvbox.State{}, d, routes[0].Flag, ep, true)
	if len(r.lines) != 3 || r.lines[1].flag != "夸克智#2" || r.lines[2].flag != "备用" {
		t.Fatalf("wrong recovery order: %+v", r.lines)
	}
	if off := newVODRecovery(tvbox.State{}, d, routes[0].Flag, ep, false); len(off.lines) != 2 || off.lines[1].flag != "夸克智#2" || off.search || len(off.hits) != 0 {
		t.Fatal("disabled automatic switching should allow only the paired transcode", off.lines)
	}
	both := tvbox.PlayRoute{Episodes: []tvbox.Episode{{Name: "S01E02.mp4", URL: "a"}, {Name: "S02E02.mp4", URL: "b"}}}
	if _, ok := matchingVODEpisode(ep, both, false); ok {
		t.Fatal("ambiguous season")
	}
	if hit, ok := matchingVODEpisode(tvbox.Episode{Name: "S02E02"}, both, false); !ok || hit.URL != "b" {
		t.Fatal(hit)
	}
	if _, ok := matchingVODEpisode(tvbox.Episode{Name: "正片"}, tvbox.PlayRoute{Episodes: []tvbox.Episode{{Name: "预告片", URL: "a"}}}, true); ok {
		t.Fatal("trailer")
	}
}
func TestVODProxyRoutes(t *testing.T) {
	for _, raw := range []string{"http://user:pass@proxy.example", "socks4://proxy.example", "http://host:0", "http://host:65536", "https://host/?key=x", "http://host/path"} {
		if vodProxyURL(raw) != nil {
			t.Fatal(raw)
		}
	}
	if vodProxyURL("socks5h://127.0.0.1:7890") == nil {
		t.Fatal("local proxy")
	}
	u, _ := http.NewRequest("GET", "https://127.0.0.1/video", nil)
	if proxyDestination(t.Context(), u.URL) {
		t.Fatal("private media")
	}
	memo := &vodHostMemo{}
	now := time.Now()
	memo.mark("a", now, true)
	if !memo.known("a", now.Add(29*time.Minute)) || memo.known("a", now.Add(30*time.Minute)) {
		t.Fatal("host TTL")
	}
	var order string
	direct, via := 503, 206
	rt := func(name string, code *int) updateRoundTrip {
		return func(r *http.Request) (*http.Response, error) {
			order += name
			if r.Header.Get("Range") != "bytes=4-" {
				t.Fatal("lost range")
			}
			return &http.Response{StatusCode: *code, Body: io.NopCloser(strings.NewReader("media"))}, nil
		}
	}
	tr := vodMediaTransport{direct: rt("D", &direct), via: rt("P", &via), proxy: "one", memo: memo}
	req, _ := http.NewRequest("GET", "https://cdn.example/video", nil)
	req.Header.Set("Range", "bytes=4-")
	check := func(expected string) {
		t.Helper()
		order = ""
		resp, err := tr.RoundTrip(req)
		if err != nil || order != expected {
			t.Fatal(order, err)
		}
		resp.Body.Close()
	}
	check("DP")
	check("P")
	tr.proxy = "two"
	check("DP")
	via = 502
	direct = 200
	check("PD")
	check("D")
	tr.proxyFirst = true
	check("PD")
	check("PD")
	via = 200
	check("P")
	tr.proxyFirst = false
	check("D")
	direct = 500
	req.Header.Set("Cookie", "x")
	check("D")
	req.Header.Del("Cookie")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	req = req.WithContext(ctx)
	check("D")
}
func TestVODOverseasRecovery(t *testing.T) {
	c := vodCursor{watchFilm(), 0, 1}
	q := overseasQuery(c)
	if q.Episode != 2 || q.Season != 1 || q.Title != "星河" {
		t.Fatal(q)
	}
	c.line().Episodes[1].GeneratedName = true
	if overseasQuery(c).Title != "" {
		t.Fatal("unidentified episode")
	}
	if overseasMedia(tvbox.MovyStream{URL: "http://localhost/foo"}, nil, "https://site.example") != nil {
		t.Fatal("unsafe media")
	}
	o := vod4K{task: mobileTask{ctx: t.Context(), status: ui.NewSignal("")}, active: ui.NewSignal(&libraryPlayback{media: "remote"})}
	original := &libraryPlayback{media: "original"}
	_, _, hooks := o.playback(original, "quality", androidPlayback{})
	hooks.recovery.fail("", false)
	if o.active.Peek() == nil {
		t.Fatal("background failure")
	}
	hooks.recovery.fail("", true)
	v, url, _ := o.playback(original, "quality", androidPlayback{})
	if v != original || url != "quality" {
		t.Fatal("original lost")
	}
}
func TestVODPlayerTools(t *testing.T) {
	if aiEndpoint("http://api.example/v1") || aiEndpoint("https://u:p@api.example/v1") || !aiEndpoint("https://api.example/v1") {
		t.Fatal("AI endpoint")
	}
	rows := aiCues([]aisub.Cue{{Start: time.Second, End: 3 * time.Second, Text: "hello", Translated: "你好"}}, true)
	if subtitleAt(rows, 1500) != "你好\nhello" || subtitleAt(rows, 3100) != "" {
		t.Fatal(rows)
	}
	a := &app{api: &apiClient{base: "https://site.example"}}
	c := vodCursor{watchFilm(), 0, 1}
	m := &vodManager{task: mobileTask{a: a}}
	chrome := libraryChrome("星河")
	var stored settings
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			ai := a.newVODAI(newSubtitleOptions(), chrome.subtitles)
			ai.tools(nil, settings{}, nil)
			o := a.newVOD4K()
			o.tools(m, c, newVODCast())
			vodProxyPreferences(stored, func(change func(*settings)) bool { change(&stored); return true })
		})
	}, 430, 2200)
	defer tt.Close()
	for _, label := range []string{"影视代理", "4K 海外源 / 节点", "AI 字幕"} {
		if tt.Click(label) != nil {
			t.Fatal(label, tt.Texts())
		}
		tt.Advance(time.Millisecond * 50)
	}
	if tt.Click("直播使用代理：关") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(50 * time.Millisecond)
	if !stored.LiveProxyEnabled || !tt.HasText("直播使用代理：开") {
		t.Fatal(tt.Texts())
	}
	if !tt.HasText("自动匹配节点") || !tt.HasText("保存影视代理") || tt.Click("翻译当前字幕") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("请先选择字幕") {
		t.Fatal(tt.Texts())
	}
}
