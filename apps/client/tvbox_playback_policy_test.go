package main

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestLiveRotationOnce(t *testing.T) {
	a, b, c := "https://cdn.example/a.m3u8", "https://cdn.example/b.m3u8", "https://cdn.example/c.m3u8"
	line := liveRotation(tvbox.LiveChannel{Name: "channel", URLs: []string{a, b, a, "", c}}, 1)
	for _, want := range []string{b, a, c} {
		if line == nil || line.raw != want {
			t.Fatalf("want %s, got %+v", want, line)
		}
		line = line.next()
	}
	if line != nil {
		t.Fatal("rotation restarted")
	}
}

func TestVODDropRefreshQuality(t *testing.T) {
	calls := 0
	p := testVOD(t, func(*http.Request) string {
		calls++
		if calls == 1 {
			return `{"url":["HD","https://cdn.example/a.mp4","SD","https://cdn.example/b.mp4"]}`
		}
		return `{"url":["SD","https://cdn.example/c.mp4","HD","https://cdn.example/d.mp4"]}`
	})
	sel := openVODFixture(t, p, `{"sites":[{"type":1,"api":"https://cms.example/api","playUrl":"json:https://p.example/qualities?url="}]}`)
	src := vodSource{sel: sel, page: vodPage{site: sel.cfg.Sites[0]}}
	r := vodRecovery{seen: map[string]bool{}, lines: []vodLine{{source: src, detailID: "id", flag: "line", ep: tvbox.Episode{URL: "token_1"}}}}
	now := time.Now()
	for _, want := range []string{"a", "d", "d", "d"} {
		if calls > 0 && !r.refreshAfterDrop(now) {
			t.Fatal("refresh not scheduled")
		}
		v, err := r.next(t.Context(), p, "https://cms.example")
		if err != nil || v.media != "https://cdn.example/"+want+".mp4" {
			t.Fatalf("%+v %v", v, err)
		}
	}
	if calls != 4 || r.refreshAfterDrop(now.Add(119*time.Second)) || !r.refreshAfterDrop(now.Add(120*time.Second)) {
		t.Fatal("refresh budget", calls)
	}
}

func TestVODResumeTailBoundary(t *testing.T) {
	h := tvbox.HistoryEntry{Position: 45 * time.Second, Duration: time.Minute}
	if vodResumePosition(h, true) != 0 || vodResumePosition(h, false) != h.Position {
		t.Fatal("tail")
	}
	h.Position -= time.Second
	if vodResumePosition(h, true) != h.Position {
		t.Fatal("early restart")
	}
}

func TestVODAutoSubtitlesRespectSelection(t *testing.T) {
	tracks := subtitleTracks([]tvbox.SubtitleTrack{{Name: "English", URL: "https://cdn.example/a.srt"}, {Lang: "zh-CN", URL: "https://cdn.example/b.srt"}})
	if len(tracks) != 2 || tracks[0].url != "https://cdn.example/b.srt" {
		t.Fatal(tracks)
	}
	c := libraryChrome("test")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	rows := []subtitleCue{{}}
	applyAutoSubtitle(ctx, c, rows)
	if c.subtitles.Peek() != nil {
		t.Fatal("stale callback")
	}
	applyAutoSubtitle(t.Context(), c, rows)
	if len(c.subtitles.Peek()) != 1 {
		t.Fatal("not loaded")
	}
	for _, manual := range [][]subtitleCue{{}, {{}, {}}} {
		c.subtitles.Set(manual)
		applyAutoSubtitle(t.Context(), c, rows)
		if len(c.subtitles.Peek()) != len(manual) {
			t.Fatal("manual choice lost")
		}
	}
}
