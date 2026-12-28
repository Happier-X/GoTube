package main

import (
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPlaybackTimingIncludesRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		c.switchNetwork("wifi")
		r := &androidRecoverySession{client: c, original: recoveryItem("primary"), startupSince: time.Now(),
			show: func(androidPlayAttempt) {}, notify: func(string) {},
			androidSourceRecovery: androidSourceRecovery{tried: map[string]bool{}, media: map[string]bool{}},
		}
		time.Sleep(2 * time.Second)
		r.mount(androidResolved{detail: recoveryItem("alternate"), media: "https://example.org/a.mp4"}, true, time.Now())
		time.Sleep(time.Second)
		r.recordPlayback()
		r.recordPlayback()
		c.recordStall(r.original, time.Now().Add(-3*time.Second))
		r.mount(androidResolved{detail: recoveryItem("second"), media: "https://example.org/b.mp4"}, true, time.Now())
		r.completeAlternate(false)
		r.completeAlternate(false)
		if got := *c.networkTotals(); got != (playbackTotals{starts: 1, totalWait: 3 * time.Second, switches: 2, recovered: 1, stalls: 1, samples: 1, beforePlayer: 2 * time.Second, playerWait: time.Second}) {
			t.Fatal(got)
		}
		c.switchNetwork("cellular")
		r.startupSince = time.Now()
		time.Sleep(time.Second)
		r.recordPlayback()
		if got := *c.networkTotals(); got != (playbackTotals{starts: 1, totalWait: time.Second}) {
			t.Fatal("cellular stats", got)
		}
		c.switchNetwork("wifi")
		if c.networkTotals().starts != 1 || c.networkTotals().recovered != 1 {
			t.Fatal("wrong network")
		}
	})
}

func TestIgnoreInterruptedPlaybackTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		c.switchNetwork("wifi")
		r := &androidRecoverySession{client: c, original: recoveryItem("a")}
		r.startupSince, r.alternateSince = time.Now(), time.Now()
		time.Sleep(time.Second)
		r.cancelTiming()
		r.recordPlayback()
		r.startupSince, r.alternateSince = time.Now(), time.Now()
		time.Sleep(time.Second)
		c.switchNetwork("cellular")
		r.recordPlayback()
		for _, v := range []searchResult{{Source: "directplay"}, {Source: "a", short: true}, {Source: "a", live: true}} {
			r.original = v
			r.startupSince, r.alternateSince = time.Now(), time.Now()
			time.Sleep(time.Second)
			r.recordPlayback()
			c.recordStall(v, time.Now())
		}
		if len(c.playbackStats) != 0 {
			t.Fatal("invalid sample", c.playbackStats)
		}
	})
}

func TestPlaybackFailureTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		r := &androidRecoverySession{client: c, original: recoveryItem("a"), active: func() bool { return true }, show: func(androidPlayAttempt) {}, notify: func(string) {}}
		r.startupSince = time.Now()
		time.Sleep(time.Second)
		r.finishFailure("无地址")
		r.startupSince = time.Now()
		time.Sleep(time.Second)
		r.playerSince = time.Now()
		time.Sleep(time.Second)
		r.finishFailure("起播失败")
		r.finishFailure("重复回调")
		r.startupSince = time.Now()
		r.finish("停止自动换源")
		got := c.networkTotals()
		if got.lookupFailures != 1 || got.playerFailures != 1 || got.failedWait != 3*time.Second || got.starts != 0 {
			t.Fatal(got)
		}
	})
}

func TestPlaybackStatsPanel(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	tt := ui.NewTester(c.playbackStatsPanel, 390, 844)
	defer tt.Close()
	toggle := func() {
		t.Helper()
		if err := tt.Click("播放统计"); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Advance(time.Millisecond)
	}
	toggle()
	if !strings.Contains(strings.Join(tt.Texts(), ""), "暂无播放数据") {
		t.Fatal(tt.Texts())
	}
	toggle()
	c.switchNetwork("wifi")
	*c.networkTotals() = playbackTotals{starts: 2, totalWait: 3 * time.Second, stalls: 2, switches: 2, recovered: 1}
	toggle()
	text := strings.Join(tt.Texts(), " ")
	for _, part := range []string{"Wi-Fi", "平均起播 1.50 秒", "卡顿 2 次", "自动换源成功 1/2 次", "50%"} {
		if !strings.Contains(text, part) {
			t.Fatal(part, text)
		}
	}
}

func TestCommentsAfterProgressOnly(t *testing.T) {
	track := &commentTrack{raw: ui.NewSignalFunc([]timedComment(nil), nil), autoLoading: ui.NewSignal(false)}
	var started, requests int
	h := androidRecoveryHooks{started: func() { started++ }, afterAdvance: func() {
		if track.beginAuto() {
			requests++
		}
	}}
	// A pause before the first real advance discards the latency sample,
	// but must not disable comments when the user resumes.
	h.started = nil
	if requests != 0 || track.autoLoading.Peek() {
		t.Fatal("early request")
	}
	h.advanced()
	h.advanced()
	if started != 0 || requests != 1 || track.beginAuto() {
		t.Fatal("duplicate request")
	}
	track.autoLoading.Set(false)
	track.manual = true
	if track.beginAuto() {
		t.Fatal("manual request lost priority")
	}
}
