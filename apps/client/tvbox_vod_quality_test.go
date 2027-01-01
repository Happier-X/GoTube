package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestVODResolutionLabels(t *testing.T) {
	for label, want := range map[string]int{
		"高清 1080P": 1080, "720p60": 720, "normal_540_0": 540,
		"2160×3840": 2160, "1920 x 1080": 1080, "4K HDR": 2160, "2k": 1440, "8K": 4320,
		"智能": 0, "线路 123": 0, "5000kbps": 0, "64kbps": 0, "720kbps": 0, "原画": 0,
	} {
		if got := vodQualityLines(label); got != want {
			t.Errorf("%q: %d, want %d", label, got, want)
		}
	}
	for _, bad := range []string{"Media3 ERROR_CODE_TIMEOUT", "Media3 ERROR_CODE_DECODING_FAILED 音频解码器失败", vodLowerPrefix + "-1", vodLowerPrefix + "1080 extra", vodLowerPrefix + "50000"} {
		if _, ok := vodFailedLines(bad); ok {
			t.Fatal("unexpected downgrade", bad)
		}
	}
}

func TestVODQualityStepDown(t *testing.T) {
	const base = "https://site.example"
	const high = "https://cdn.example/auto.mp4"
	const mid = "https://cdn.example/720.mp4"
	const low = "https://cdn.example/480.mp4"
	const tried = "https://cdn.example/900.mp4"
	choices := []streamQuality{{"智能", high}, {"480p", low}, {"原画", "https://cdn.example/original.mp4"}, {"4K", "https://cdn.example/4k.mp4"}, {"900P", tried + "#fragment"}, {"720P", mid}}
	r := &vodResolver{selected: high, choices: choices, reply: playbackReply{urls: []string{low, mid}}}
	session := &vodRecovery{resolver: r, seen: map[string]bool{high: true, tried: true}, current: vodLine{flag: "原画"}, lines: []vodLine{{flag: "转码"}}}
	if session.qualityFloor() != 480 || session.queueLowerQuality(480) || session.queueLowerQuality(0) {
		t.Fatal("automatic quality requires a higher measured size")
	}
	if lines, ok := vodFailedLines(vodLowerPrefix + "1080"); !ok || !session.queueLowerQuality(lines) {
		t.Fatal("missing lower tier")
	}
	for _, want := range []string{mid, low} {
		v, err := session.next(t.Context(), vodProfile{api: &apiClient{}}, base)
		if err != nil || v.media != want || len(session.lines) != 1 {
			t.Fatal(v, err)
		}
		if want == mid && (session.qualityFloor() != -1 || !session.queueLowerQuality(0)) {
			t.Fatal("named quality does not require measured size")
		}
	}
	if session.qualityFloor() != 0 || session.queueLowerQuality(1080) {
		t.Fatal("quality loop")
	}
	if _, err := r.selectQuality(t.Context(), vodProfile{api: &apiClient{}}, high, base); err != nil || len(r.choices) != len(choices) {
		t.Fatal("lost manual quality", err)
	}
}

func TestVODLowerPreservesSeek(t *testing.T) {
	seek := 33*time.Second + 420*time.Millisecond
	rate := ui.NewSignal(2)
	c := androidPlayback{quality: &episodeQuality{position: 18 * time.Second}, vodSkip: &vodPlaybackSkip{}, recovery: &androidRecoveryHooks{pendingSeek: &seek, rate: rate}}
	c.vodRecoveryHooks(func(string, bool) {})
	if c.vodRetryPosition() != seek || c.recovery.rate != rate {
		t.Fatal("lost pending seek or speed")
	}
	if to, manual := c.initialSeek(18, 0, 120*time.Second); !manual || to != seek {
		t.Fatal(to, manual)
	}
}
