package main

import (
	"github.com/egoist/mygo/ui"
	"testing"
	"time"
)

func TestWindowsVODAudioSelection(t *testing.T) {
	p := &platformPlayer{audio: ui.NewSignalFunc([]webAudioTrack{{"汉语", true}, {"英语", false}}, nil)}
	rec := new(vodRecorder)
	tt := newTestUI(t, func() { ui.Column().Children(func() { p.audioTools(rec) }) }, 470, 540)
	defer tt.Close()
	if tt.Click("音轨 2 · 英语") != nil || len(p.pending) != 1 || p.pending[0].Name != "audio" || p.pending[0].Value != 1 {
		t.Fatal(tt.Texts(), p.pending)
	}
	if rec.audioChoice() != trackKey("英语") {
		t.Fatal("manual selection not saved")
	}
	p.audio.Set(nil)
	tt.Advance(time.Second)
	if tt.HasText("音轨 2 · 英语") {
		t.Fatal(tt.Texts())
	}
}

func TestWindowsRestoreAudioOnce(t *testing.T) {
	rec := new(vodRecorder)
	rec.rememberAudio("英语")
	p := &platformPlayer{audio: ui.NewSignalFunc([]webAudioTrack(nil), nil)}
	tt := newTestUI(t, func() { ui.Column().Children(func() { p.audioTools(rec) }) }, 470, 540)
	defer tt.Close()
	p.audio.Set([]webAudioTrack{{"eng", false}, {"国语", true}})
	tt.Advance(time.Second)
	if len(p.pending) != 1 || p.pending[0].Name != "audio" || p.pending[0].Value != 0 {
		t.Fatal(p.pending)
	}
	p.pending = nil
	p.audio.Set([]webAudioTrack{{"eng", true}, {"国语", false}})
	tt.Advance(time.Second)
	p.audio.Set([]webAudioTrack{{"eng", false}, {"国语", true}})
	tt.Advance(time.Second)
	if len(p.pending) != 0 {
		t.Fatal("reapplied selection")
	}
}

func TestWindowsMediaURL(t *testing.T) {
	const site = "https://tv.example/base"
	for _, tc := range []struct {
		address string
		allowed bool
	}{
		{"https://cdn.example/vod/episode.m3u8?ticket=sample", true},
		{"https://cdn.example/vod/episode.mp4", true},
		{"https://tv.example/base/api/proxy-m3u8?url=media", false},
		{"https://tv.example/base/api/proxy/vod/m3u8?url=media", false},
		{"https://user:password@cdn.example/episode.mp4", false},
		{"http://cdn.example/vod/episode.mp4", false},
	} {
		if allowed := platformMediaURLProblem(tc.address, site) == ""; allowed != tc.allowed {
			t.Errorf("platformMediaURLProblem(%q) allowed = %v, want %v", tc.address, allowed, tc.allowed)
		}
	}
}
