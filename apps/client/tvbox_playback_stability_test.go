package main

import (
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestMKVSubtitlePreference(t *testing.T) {
	en := media.SubtitleTrack{TrackNum: 1, Language: "eng", Default: true}
	forced := media.SubtitleTrack{TrackNum: 2, Forced: true}
	zh := media.SubtitleTrack{TrackNum: 3, Language: "zh-Hans"}
	def := media.SubtitleTrack{TrackNum: 4, Name: "繁體中文", Default: true}
	pgs := media.SubtitleTrack{TrackNum: 5, Language: "chi", Codec: "S_HDMV/PGS"}
	other := media.SubtitleTrack{TrackNum: 6, Language: "eng", Codec: "S_HDMV/PGS", Default: true}
	for _, tc := range []struct {
		tracks []media.SubtitleTrack
		want   uint64
	}{
		{nil, 0}, {[]media.SubtitleTrack{en}, 1}, {[]media.SubtitleTrack{en, forced}, 2},
		{[]media.SubtitleTrack{en, forced, zh}, 3}, {[]media.SubtitleTrack{zh, def}, 4},
		{[]media.SubtitleTrack{pgs, def}, 4}, {[]media.SubtitleTrack{other, pgs}, 5},
		{[]media.SubtitleTrack{other}, 0}, {[]media.SubtitleTrack{{TrackNum: 7, Name: "Chichewa"}}, 0},
	} {
		if got := pickMKVSubtitle(tc.tracks); got != tc.want {
			t.Errorf("%+v => %d, want %d", tc.tracks, got, tc.want)
		}
	}
}

func TestVODBufferClassification(t *testing.T) {
	now := time.Now()
	state := platformVideoState{Ready: true, Position: 50 * time.Second}
	stall := androidPlaybackStall{vod: true, started: true, wasReady: true, since: now}
	tick := func(second int, ms int, reason string) {
		t.Helper()
		_, got := stall.checkMedia(now.Add(time.Duration(second)*time.Second), state, false, 34, mediaBuffer{true, state.Position + time.Duration(ms)*time.Millisecond})
		if got != reason {
			t.Fatalf("at %d with %d ms ahead: %q want %q", second, ms, got, reason)
		}
	}
	tick(0, 0, "")
	tick(8, 100, "")
	tick(17, 100, "")
	tick(18, 100, noMediaData)
	stall.reset(now.Add(19*time.Second), state.Position, 34)
	tick(20, 5000, "")
	tick(27, 6000, "")
	tick(28, 7000, decoderStalled)
	stall.reset(now.Add(29*time.Second), state.Position, 34)
	tick(30, 0, "")
	// A seek gets its own deadline even when no data was coming in.
	if _, reason := stall.checkMedia(now.Add(32*time.Second), state, true, 34, mediaBuffer{true, 0}); reason != "" {
		t.Fatal(reason)
	}
	tick(39, 0, "")
	r := vodRecovery{resolver: &vodResolver{}}
	if r.retryInterruption(decoderStalled, now) || !r.retryInterruption(noMediaData, now) {
		t.Fatal("wrong refresh decision")
	}
	r.refreshCurrent = false
	if r.retryInterruption(noMediaData, now.Add(time.Second)) || !r.retryInterruption(noMediaData, now.Add(2*time.Minute)) {
		t.Fatal("no-data retry budget")
	}
}

func TestLiveReconnectAndProxyPreference(t *testing.T) {
	prefs := settings{VODProxy: "http://127.0.0.1:7890"}
	if prefs.liveProxy() != "" {
		t.Fatal("VOD proxy unexpectedly used for live")
	}
	prefs.LiveProxyEnabled = true
	if prefs.liveProxy() != prefs.VODProxy {
		t.Fatal("missing proxy")
	}
	prefs.VODProxy = "invalid proxy"
	if prefs.liveProxy() != "" {
		t.Fatal("invalid proxy")
	}
	ch := tvbox.LiveChannel{URLs: []string{"https://cdn.example/one.m3u8", "https://cdn.example/two.m3u8"}}
	line := liveRotation(ch, 0)
	line.proxy = true
	v, err := line.play(t.Context())
	if err != nil || v.retryLine == nil || !v.retryLine.proxy {
		t.Fatal(v, err)
	}
	second, err := v.retryLine.play(t.Context())
	if err != nil || second.media != v.media || second.retryLine != nil || second.nextLine == nil || !second.nextLine.proxy {
		t.Fatal(second, err)
	}
	last, err := second.nextLine.play(t.Context())
	if err != nil || last.nextLine != nil || last.retryLine == nil || last.media != ch.URLs[1] {
		t.Fatal(last, err)
	}
}
