package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// MyDouyin 224818d0 drama_autoline.go starts a fresh five-second wait on
// resume. GoTube additionally bounds preparation, seek and rebuffer time.
func TestVODRuntimeWatch(t *testing.T) {
	now := time.Unix(1000000, 0)
	s := androidPlaybackStall{vod: true, since: now, buffered: -1}
	check := func(after time.Duration, ready, seeking bool, want string) {
		t.Helper()
		if _, got := s.check(now.Add(after), ready, seeking, -1); got != want {
			t.Fatalf("%v: got %q, want %q", after, got, want)
		}
	}
	check(9*time.Second-time.Millisecond, false, false, "")
	check(9*time.Second, false, false, "等待媒体就绪超时")
	s.ready(now, 0, -1, false)
	check(5*time.Second-time.Millisecond, true, false, "")
	now = now.Add(time.Hour) // background or pause, then resume
	s.reset(now, 0, -1)
	s.ready(now.Add(4*time.Second), 0, -1, false)
	check(4*time.Second, true, false, "")
	check(5*time.Second, true, false, "媒体就绪后未能起播")
	s.reset(now, 0, -1)
	s.ready(now.Add(7*time.Second), time.Minute, -1, true)
	check(8*time.Second, false, true, "未能定位到播放进度")
	s.reset(now, time.Minute, -1)
	if !s.advance(now, 61*time.Second) {
		t.Fatal("no clock progress")
	}
	s.ready(now.Add(7*time.Second), 0, -1, false)
	if s.advance(now.Add(7*time.Second), 61*time.Second) {
		t.Fatal("rebuffer counted as progress")
	}
	check(8*time.Second, false, false, "重新缓冲超时")
	check(8*time.Second, true, false, "播放进度停滞")
	if !s.advance(now.Add(8*time.Second), 62*time.Second) {
		t.Fatal("did not resume")
	}
	check(9*time.Second, true, false, "")
}

// tvSeek, seekRunsOut and ended use different thresholds for a deliberate
// forward seek and for normal playback.
func TestVODRuntimeTail(t *testing.T) {
	v := platformVideoState{Ready: true, Playing: true, Duration: time.Minute, Position: time.Second}
	for _, tc := range []struct {
		playing      bool
		target, want time.Duration
		end          bool
	}{
		{true, 58999 * time.Millisecond, 58999 * time.Millisecond, false},
		{true, 59 * time.Second, time.Minute, true},
		{false, time.Minute, 59 * time.Second, false},
		{true, -time.Second, 0, false},
	} {
		if to, end := vodSeekTarget(v, tc.target, tc.playing); to != tc.want || end != tc.end {
			t.Fatal(tc, to, end)
		}
	}
	v.Position = v.Duration - 301*time.Millisecond
	if vodAtEnd(v) {
		t.Fatal("ended early")
	}
	v.Position += time.Millisecond
	if !vodAtEnd(v) {
		t.Fatal("missed final frames")
	}
	if _, finish := vodSeekTarget(v, 59*time.Second, true); finish {
		t.Fatal("rewind advanced episode")
	}
	v.Playing = false
	if vodAtEnd(v) {
		t.Fatal("pause advanced episode")
	}
}

func TestVODRuntimeApplyStart(t *testing.T) {
	c := androidPlayback{vodSkip: &vodPlaybackSkip{}, quality: &episodeQuality{position: time.Minute, play: ui.NewSignal(false)}}
	h := c.vodRecoveryHooks(nil)
	h.rate = ui.NewSignal(2)
	if at, manual := c.initialSeek(60, 10*time.Second, time.Minute); manual || at != 10*time.Second {
		t.Fatal("finished cut", at)
	}
	if at, _ := c.initialSeek(60, 10*time.Second, 25*time.Second); at != 0 {
		t.Fatal("short cut", at)
	}
	h.requestManualSeek(0, time.Minute)
	next := c.vodRecoveryHooks(nil)
	if at, manual := c.initialSeek(60, 10*time.Second, time.Minute); !manual || at != 0 || next.rate != h.rate || c.playIntent().Peek() {
		t.Fatal("same episode switch", at, manual)
	}
}
