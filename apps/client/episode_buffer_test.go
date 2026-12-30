package main

import (
	"context"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestEpisodeRequestsOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		h := newRecoveryHarness(t, func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/skipconfigs":
				time.Sleep(1400 * time.Millisecond)
				return updateResponse(200, `{"enable":true,"intro_time":12,"outro_time":-20}`), nil
			case "/api/source-detail":
				if r.URL.Query().Get("fresh") != "1" {
					t.Error("not fresh")
				}
				time.Sleep(100 * time.Millisecond)
				return playable("primary"), nil
			}
			t.Error("unexpected fallback", r.URL.Path)
			return updateResponse(404, ""), nil
		})
		h.loadSkip = true
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
		if h.skip == nil || h.skip.Peek().ready || time.Since(start) != 100*time.Millisecond {
			t.Fatal("media preparation waited on preferences", time.Since(start))
		}
		var applied int
		var p settings
		hooks := androidRecoveryHooks{skip: h.skip}
		tt := newTestUI(t, func() {
			hooks.onSkipReady(func(cfg *skipConfig) {
				applied++
				p = applyVideoSkip(settings{}, cfg)
			})
		}, 390, 844)
		defer tt.Close()
		if applied != 0 {
			t.Fatal("premature settings")
		}
		h.until(t, 2*time.Second, func() bool { return h.skip.Peek().ready })
		tt.Advance(time.Millisecond)
		if applied != 1 || p.IntroSeconds != 12 || p.OutroSeconds != 20 || h.primaryPending || h.searched {
			t.Fatal("slow settings triggered recovery or were lost", applied, p.IntroSeconds, p.OutroSeconds)
		}
	})
}

func TestSkipTimeoutAndSourceChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRecoveryHarness(t, func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("source") == "a" {
				return updateResponse(200, `{"enable":true,"intro_time":30}`), nil
			}
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		h.loadSkip = true
		h.prepareSkip(recoveryItem("a"))
		old := h.skip
		synctest.Wait()
		h.prepareSkip(recoveryItem("b"))
		start := time.Now()
		h.until(t, 2*time.Second, func() bool { return h.skip.Peek().ready })
		if old.Peek().ready || h.skip.Peek().config != nil || time.Since(start) != 1500*time.Millisecond {
			t.Fatal("wrong source or deadline")
		}
		p := applyVideoSkip(settings{IntroSeconds: 8}, h.skip.Peek().config)
		if p.IntroSeconds != 8 {
			t.Fatal("timeout dropped local preferences")
		}
		h.prepareSkip(searchResult{Source: shortDramaSource, ID: "short", short: true})
		if h.skip != nil {
			t.Fatal("short drama requested skip settings")
		}
	})
}

func TestSkipReadyBeforePlayerMount(t *testing.T) {
	hooks := androidRecoveryHooks{skip: ui.NewSignal(playbackSkip{ready: true, config: &skipConfig{Enable: false}})}
	applied := 0
	p := settings{IntroSeconds: 12, OutroSeconds: 30}
	tt := newTestUI(t, func() {
		hooks.onSkipReady(func(cfg *skipConfig) {
			applied++
			p = applyVideoSkip(p, cfg)
		})
	}, 390, 844)
	defer tt.Close()
	if applied != 1 || p.IntroSeconds != 0 || p.OutroSeconds != 0 {
		t.Fatal("cached disabled skip was not applied before playback", applied)
	}
}

func TestPreparedEpisodeOwnership(t *testing.T) {
	if nearEpisodeEnd(89, 100) || !nearEpisodeEnd(90, 100) || nearEpisodeEnd(0, 0) || nearEpisodeEnd(100, 100) {
		t.Fatal("threshold")
	}
	c := newAPIClient("https://site.example", "test")
	item := searchResult{Source: "src", ID: "id"}
	fake := new(platformPlayer)
	p := &preparedEpisode{client: c, detail: item, index: 1, player: fake, state: platformVideoState{Ready: true, Duration: time.Minute}, expires: time.Now().Add(time.Minute)}
	if p.matches(newAPIClient(c.base, "other"), item, 1) || p.matches(c, item, 0) || p.matches(c, searchResult{Source: "other", ID: "id"}, 1) {
		t.Fatal("crossed scope")
	}
	p.detail.EpisodeTitles = []string{"EP03", "EP02", "EP01"}
	old := item
	old.routeEpisode = "EP01"
	if p.matches(c, old, 1) {
		t.Fatal("reused wrong preloaded episode after update")
	}
	p.detail = item
	p.state.Error = "failed"
	if p.matches(c, item, 1) {
		t.Fatal("accepted broken player")
	}
	p.state.Error = ""
	ctx, cancel := context.WithCancel(t.Context())
	a := &app{api: c}
	b := episodeBuffer{target: 1, staged: ui.NewSignal(p), cancel: cancel, current: item, client: c}
	p.stop = func() {}
	tt := newTestUI(t, func() {
		b.view = ui.Current()
		ui.Button("切到 0").OnClick(func() { b.handoff(a, 0) })
		ui.Button("切到 1").OnClick(func() { b.handoff(a, 1) })
	}, 390, 844)
	defer tt.Close()
	if err := tt.Click("切到 0"); err != nil {
		t.Fatal(err)
	}
	if a.prepared != nil || b.staged.Peek() != p {
		t.Fatal("wrong selection took player")
	}
	if err := tt.Click("切到 1"); err != nil {
		t.Fatal(err)
	}
	if b.staged.Peek() != nil || ctx.Err() == nil {
		t.Fatal("old work still attached")
	}
	if a.takePrepared(item, 1) != p || p.player != fake || a.takePrepared(item, 1) != nil {
		t.Fatal("handoff must transfer the same instance once")
	}
}

func TestPreloadSafetyAndPlaybackPriority(t *testing.T) {
	const site = "https://site.example"
	for _, raw := range []string{"https://cdn.example/1.m3u8?temporary=1", "https://cdn.example/a.MP4"} {
		if !supportedPreload(raw, site) {
			t.Error("supported direct episode rejected")
		}
	}
	for _, raw := range []string{"http://cdn.example/1.mp4", "https://site.example/api/proxy/vod/a.m3u8", "https://cdn.example/live.flv", "file:///a.mp4"} {
		if supportedPreload(raw, site) {
			t.Error("unsafe prefetch")
		}
	}
	for _, cur := range []platformVideoState{
		{Playing: false, Position: 91 * time.Second, Duration: 100 * time.Second},
		{Playing: true, Position: 91 * time.Second, Duration: 100 * time.Second},
		{Playing: true, Position: 20 * time.Second, Duration: 100 * time.Second},
	} {
		ctx, stop := context.WithCancel(t.Context())
		b := episodeBuffer{previous: cur.Position - time.Second, staged: ui.NewSignal[*preparedEpisode](nil), cancel: stop}
		b.tick(&app{preloadWifi: ui.NewSignal(true)}, cur, 93, 1, 0)
		if ctx.Err() == nil || b.attempts != 0 {
			t.Fatal("background work should yield")
		}
	}
}

func TestPreloadTracksVisibleEpisode(t *testing.T) {
	d := searchResult{Source: "tv", ID: "show", Title: "测试", Episodes: []string{"one", "two", "three", "four"}}
	v := newEpisodeView(&d, 0)
	v.history, v.identity = newEpisodeHistory(nil, "site", "user"), progressIdentity(&d)
	b := episodeBuffer{current: d, target: -1, staged: ui.NewSignal[*preparedEpisode](nil)}
	tt := newTestUI(t, func() {
		ui.Watch(func() int { return b.preloadTarget(0, v) }, func(target, _ int) { b.retargetTo(0, target) })
	}, 360, 660)
	defer tt.Close()
	if b.target != 1 {
		t.Fatal(b.target)
	}
	ctx, stop := context.WithCancel(t.Context())
	b.cancel = stop
	b.attempts = 1
	b.retarget(0, v)
	if ctx.Err() != nil || b.attempts != 1 {
		t.Fatal("unchanged target restarted")
	}
	v.hidden.Set(map[int]bool{1: true})
	b.retarget(0, v)
	if b.target != 2 || ctx.Err() == nil || b.attempts != 0 || b.cancel != nil {
		t.Fatal("old preload not canceled", b.target)
	}
	v.history.checkpoint(&d, 2, 23)
	b.retarget(0, v)
	if b.target != -1 {
		t.Fatal("preload cannot resume or jump past a partial episode")
	}
	v.hidden.Set(map[int]bool{1: true, 2: true})
	b.retarget(0, v)
	if b.target != 3 {
		t.Fatal(b.target)
	}
	v.hidden.Set(map[int]bool{1: true, 2: true, 3: true})
	b.retarget(0, v)
	if b.target != -1 {
		t.Fatal("all remaining episodes hidden")
	}
}

func TestPreloadAttemptLimit(t *testing.T) {
	b := episodeBuffer{target: 1, attempts: 2, previous: 90 * time.Second, staged: ui.NewSignal[*preparedEpisode](nil)}
	b.tick(&app{preloadWifi: ui.NewSignal(true)}, platformVideoState{Playing: true, Position: 91 * time.Second, Duration: 100 * time.Second}, 100, 1, 0)
	if b.cancel != nil || b.attempts != 2 {
		t.Fatal("retry limit exceeded")
	}
}

func TestNetworkLossReleasesPreload(t *testing.T) {
	a := &app{preloadWifi: ui.NewSignal(true)}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	released := 0
	b := &episodeBuffer{target: 1, cancel: stop, staged: ui.NewSignal(&preparedEpisode{stop: func() { released++ }})}
	tt := newTestUI(t, func() {
		b.watchNetwork(a.preloadWifi)
	}, 390, 844)
	defer tt.Close()
	if ctx.Err() != nil || released != 0 {
		t.Fatal("cancelled on validated Wi-Fi")
	}
	a.setPreloadWifi(false)
	tt.Advance(time.Millisecond)
	if ctx.Err() == nil || b.cancel != nil || b.staged.Peek() != nil || released != 1 {
		t.Fatal("network loss did not release staged player and active request")
	}
	b.previous = 93 * time.Second
	b.tick(a, platformVideoState{Playing: true, Position: 94 * time.Second, Duration: 100 * time.Second}, 100, 1, 0)
	if b.attempts != 0 {
		t.Fatal("ineligible network consumed a retry")
	}
	a.setPreloadWifi(true)
	a.prepared = &preparedEpisode{stop: func() { released++ }}
	a.setPreloadWifi(false)
	if a.prepared != nil || released != 2 {
		t.Fatal("network loss during handoff")
	}
}

func TestPreloadBudget(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		pos, total, end, percent int
		speed                    float64
		want                     bool
	}{
		{"unknown buffer", 360, 400, 400, -1, 1, false},
		{"normal", 360, 400, 400, 92, 1, true},
		{"double needs more", 360, 400, 400, 92, 2, false},
		{"double enough", 360, 400, 400, 94, 2, true},
		{"boost", 360, 400, 400, 94, 3, false},
		{"boost enough", 360, 400, 400, 96, 3, true},
		{"fully buffered ending", 396, 400, 400, 100, 3, true},
		{"long film", 5400, 6000, 6000, 100, 1, false},
		{"slow playback", 360, 400, 400, 100, 0.75, false},
		{"before skipped credits", 360, 500, 400, 76, 2, true},
		{"no skip", 360, 500, 500, 76, 2, false},
		{"at credits", 400, 500, 400, 100, 1, false},
	} {
		if got := preloadBudget(false, time.Duration(tc.pos)*time.Second, time.Duration(tc.total)*time.Second, tc.percent, tc.speed, time.Duration(tc.end)*time.Second); got != tc.want {
			t.Error(tc.name, got)
		}
	}
}

func TestFailedPreloadBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	b := &episodeBuffer{target: 1, attempts: 1, cancel: cancel, previous: 92 * time.Second, staged: ui.NewSignal[*preparedEpisode](nil)}
	b.failed()
	b.tick(&app{preloadWifi: ui.NewSignal(true)}, platformVideoState{Playing: true, Position: 93 * time.Second, Duration: 100 * time.Second}, 100, 1, 0)
	if b.cancel != nil || ctx.Err() == nil || b.attempts != 1 || !b.retryAfter.After(time.Now()) {
		t.Fatal("failed request leaked or retried immediately")
	}
}
