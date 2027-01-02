package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAndroidPandaRecovery(t *testing.T) {
	for _, label := range []string{"第4集", "第5集"} {
		t.Run(label, func(t *testing.T) {
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				switch req.URL.Path {
				case "/api/search/ws":
					return updateResponse(404, ""), nil
				case "/api/search":
					return updateResponse(200, `{"results":[]}`), nil
				}
				return updateResponse(400, `{"error":"无效的API来源"}`), nil
			})
			p := testVOD(t, func(req *http.Request) string {
				if req.URL.Host == "www.ikanpp.com" {
					return "{}"
				}
				return `{"list":[{"vod_id":"7","vod_name":"剧","vod_year":"2026","vod_play_from":"正片","vod_play_url":"第4集$https://cdn.example/4.mp4#第3集$https://cdn.example/3.mp4"}]}`
			})
			a := &app{router: ui.NewRouter("/play/360zy.com/1")}
			h.original.Source, h.original.routeEpisode = "360zy.com", label
			h.identity = h.original
			h.tryPanda = func() {
				if !h.searched || len(h.pending) != 0 {
					t.Fatal("PandaTV started before server candidates were exhausted")
				}
				h.recoverPanda(p, a)
			}
			h.start(false)
			h.until(t, 2*time.Second, func() bool { return h.view.failed || a.vodNav.next > 0 })
			if label == "第5集" {
				if !h.view.failed || !strings.Contains(h.view.message, "没有更多可自动尝试的片源。") {
					t.Fatal(h.view.message, a.router.Path())
				}
				return
			}
			entry := a.vodNav.find("1")
			if a.router.Path() != "/play/local/1/vod/start" || entry.cursor.episode().Name != label || entry.at != 76*time.Second {
				t.Fatal(a.router.Path(), entry, h.view.message)
			}
		})
	}
}

func TestAndroidSourceCandidates(t *testing.T) {
	original := searchResult{Source: "original", ID: "1", Title: "Series", Year: "2026", DoubanID: 42}
	item := func(source string, weight float64, episodes ...string) searchResult {
		return searchResult{Source: source, ID: "1", Title: original.Title, Year: original.Year, Weight: weight, Episodes: episodes}
	}
	wrongYear := item("remake", 100, "one", "two")
	wrongYear.Year = "1990"
	wrongID := item("different-series", 100, "one", "two")
	wrongID.DoubanID = 99
	in := []searchResult{
		original, item("missing", 100, "one"), item("blank", 100, "one", " "),
		wrongYear, wrongID, item("weaker", 1, "one", "two"),
		item("tb_t4_0123456789abcdefabcd", 20), item("best", 30, "one", "two"), item("best", 30, "one", "two"),
	}
	got := androidSourceCandidates(original, 1, in)
	if len(got) != 3 || got[0].Source != "best" || got[1].Source != "tb_t4_0123456789abcdefabcd" || got[2].Source != "weaker" {
		t.Fatalf("unexpected candidates: %+v", got)
	}
	// A lazy result must still pass fresh detail validation before mounting.
	if hasPlaybackEpisode(got[1], 1) || hasPlaybackEpisode(item("tb_t4_0123456789abcdefabcd", 20, "one"), 1) {
		t.Fatal("a missing second episode must never resolve to the first")
	}
}

func TestAndroidRecoveryRetainsEpisodeAndPosition(t *testing.T) {
	r := androidSourceRecovery{index: 3, position: 54, tried: make(map[string]bool)}
	original := searchResult{Source: "original", ID: "1"}
	old := r.begin(original)
	r.observe(old, videoState{Ready: true, PositionMS: 76000, DurationMS: 100000})
	options := []searchResult{original, {Source: "b"}, {Source: "b"}, {Source: "c"}, {Source: "d"}, {Source: "e"}}
	for _, want := range []string{"b", "c", "d", "e"} {
		next, ok := r.next(options)
		if !ok || next.Source != want {
			t.Fatalf("got %q (%v), want %q", next.Source, ok, want)
		}
		current := r.begin(next)
		if r.observe(old, videoState{Ready: true, PositionMS: 1000, DurationMS: 100000, Checkpoint: true}) ||
			r.observe(old, videoState{Ready: true, PositionMS: 100000, DurationMS: 100000, Ended: true}) {
			t.Fatal("retired player could update history or advance episodes")
		}
		r.observe(current, videoState{})
		if r.index != 3 || r.position != 76 {
			t.Fatalf("attempt changed episode or resume point: %+v", r)
		}
		old = current
	}
	if _, ok := r.next(options); ok {
		t.Fatal("repeated an exhausted source")
	}
	if _, ok := (&androidSourceRecovery{tried: map[string]bool{detailPath("b", ""): true}}).next(options[1:3]); ok {
		t.Fatal("exhausted candidates could repeat")
	}
}

func TestAndroidAutoSourcePreference(t *testing.T) {
	for _, tt := range []struct {
		settings string
		wantTry  bool
	}{
		{`{"auto_next":true}`, true},
		{`{"disable_auto_source":true}`, false},
	} {
		var prefs settings
		if err := json.Unmarshal([]byte(tt.settings), &prefs); err != nil {
			t.Fatal(err)
		}
		r := androidSourceRecovery{disabled: prefs.DisableAutoSource}
		if _, ok := r.next([]searchResult{{Source: "alternate"}}); ok != tt.wantTry {
			t.Fatalf("%s: attempted=%v", tt.settings, ok)
		}
	}
}

func TestAndroidStallRequiresContinuousPlaybackIntent(t *testing.T) {
	now := time.Now()
	for _, tt := range []struct {
		ready, started, seeking bool
		seconds                 int
	}{{false, false, false, 9}, {true, false, false, 6}, {true, true, false, 8}, {true, false, true, 8}} {
		stall := androidPlaybackStall{since: now, started: tt.started}
		limit := time.Duration(tt.seconds) * time.Second
		for _, elapsed := range []time.Duration{0, 3*time.Second - time.Millisecond, 3 * time.Second, limit - time.Millisecond, limit} {
			warm, reason := stall.check(now.Add(elapsed), tt.ready, tt.seeking, 0)
			if (reason != "") != (elapsed >= limit) || warm != (elapsed >= 3*time.Second && elapsed < limit) {
				t.Fatalf("%+v at %v: %v %s", tt, elapsed, warm, reason)
			}
		}
		stall.reset(now.Add(time.Hour), 0, -1)
		if warm, reason := stall.check(now.Add(time.Hour+time.Second), tt.ready, tt.seeking, -1); warm || reason != "" {
			t.Fatal("pause, picker or background counted as a stall")
		}
	}
	s := androidPlaybackStall{since: now}
	if !s.advance(now, time.Second) || s.advance(now.Add(5*time.Second), 0) || s.advance(now.Add(7*time.Second), time.Second) {
		t.Fatal("jitter counted as progress")
	}
	for i := 1; i <= 12; i++ {
		warm, reason := s.check(now.Add(time.Duration(i)*time.Second), true, false, i)
		if warm || (reason != "") != (i == 12) {
			t.Fatalf("buffer grace at %d: %v %s", i, warm, reason)
		}
	}
	if !s.advance(now.Add(13*time.Second), 2*time.Second) {
		t.Fatal("failed to recover")
	}
	if warm, reason := s.check(now.Add(14*time.Second), true, false, 12); warm || reason != "" {
		t.Fatal("recovery did not reset watchdog")
	}
}

func TestOfflinePlaybackSeek(t *testing.T) {
	movie := phoneMovie{Resume: 25, Title: "offline"}
	c := movie.playback()
	if c.recovery != nil {
		t.Fatal("offline playback should never switch sources")
	}
	if !c.guardSeek() {
		t.Error("offline rewind can be interrupted by an old end event")
	}
	if !c.waitingForDuration(movie.Resume, 0) || !c.waitingForDuration(movie.Resume, -time.Millisecond) {
		t.Error("first play lost the saved point before duration became available")
	}
	if c.waitingForDuration(0, 0) || c.waitingForDuration(movie.Resume, time.Minute) {
		t.Fatal("unnecessary wait")
	}
	if to, manual := c.recovery.initialSeek(movie.Resume, 0, time.Minute); manual || to != 25*time.Second {
		t.Fatal("wrong offline resume", to)
	}
	room := androidPlayback{readOnly: true}
	if room.guardSeek() || room.waitingForDuration(25, 0) {
		t.Fatal("unrelated player affected")
	}
	online := androidPlayback{recovery: &androidRecoveryHooks{}}
	online.recovery.requestManualSeek(0, time.Minute)
	if !online.guardSeek() || !online.waitingForDuration(0, 0) {
		t.Fatal("pending restart lost during rendition switch")
	}
}

func TestOfflinePlaybackTailSeek(t *testing.T) {
	const duration = 20 * time.Second
	const target = 18800 * time.Millisecond
	now := time.Now()
	zero := platformVideoState{Ready: true, Playing: true, Position: time.Millisecond, Duration: duration}
	end := platformVideoState{Ready: true, Ended: true, Duration: duration}
	var guard offlineTailSeek
	if guard.missed(now, end, target, duration) {
		t.Fatal("stale EOF triggered a retry")
	}
	to := target
	for _, want := range []time.Duration{17500 * time.Millisecond, 14500 * time.Millisecond, 9500 * time.Millisecond} {
		if guard.missed(now, zero, to, duration) || !guard.missed(now.Add(60*time.Millisecond), end, to, duration) {
			t.Fatal("missed immediate EOF", to)
		}
		next, ok := guard.fallback(to, duration)
		if !ok || next != want {
			t.Fatal("wrong retry", next, ok)
		}
		to = next
	}
	if _, ok := guard.fallback(to, duration); ok {
		t.Fatal("unbounded retry")
	}
	for _, pos := range []time.Duration{0, time.Second, 9 * time.Second, duration, duration + time.Second} {
		guard.missed(now, zero, pos, duration)
		if guard.missed(now, end, pos, duration) {
			t.Fatal("unexpected retry", pos)
		}
	}
	guard = offlineTailSeek{}
	if next, ok := guard.fallback(1620*time.Millisecond, 4120*time.Millisecond); !ok || next != 0 {
		t.Fatal("short clip retry", next, ok)
	}
	if _, ok := guard.fallback(0, 4120*time.Millisecond); ok {
		t.Fatal("repeated restart")
	}
	for _, event := range []platformVideoState{{Ready: true, Position: target}, {Ready: true, Error: "decoder"}, {}} {
		guard.missed(now, zero, target, duration)
		guard.missed(now, event, target, duration)
		if guard.missed(now, end, target, duration) {
			t.Fatal("unrelated EOF", event)
		}
	}
	guard.missed(now, zero, target, duration)
	if guard.missed(now.Add(time.Second), end, target, duration) {
		t.Fatal("late EOF")
	}
	end.Position = duration
	guard.missed(now, zero, target, duration)
	if guard.missed(now, end, target, duration) {
		t.Fatal("real end of video")
	}
}

func TestOfflinePlaybackSingleKeyframe(t *testing.T) {
	now := time.Now()
	const duration = 11960 * time.Millisecond
	for _, target := range []time.Duration{time.Second, 3 * time.Second, 8 * time.Second, 11 * time.Second} {
		s := newOfflineTailSeek(target, false)
		ack := platformVideoState{Ready: true, Position: target, Duration: duration}
		s.pausedLanding(ack, target, duration)
		s.resume(now, ack, duration)
		end := platformVideoState{Ready: true, Ended: true, Duration: duration}
		if !s.retryNeeded(now.Add(3*time.Millisecond), false, end, target, duration) {
			t.Errorf("missed reset at %v", target)
			continue
		}
		to := target
		for attempt := 0; attempt < 3 && to > 0; attempt++ {
			next, ok := s.fallback(to, duration)
			if !ok || next >= to {
				break
			}
			if s.retryFrom != target {
				t.Fatal("lost original target", target, s.retryFrom)
			}
			to = next
		}
		if to != 0 {
			t.Errorf("seek to %v stopped at %v instead of the first frame", target, to)
		}
		if _, ok := s.fallback(0, duration); ok {
			t.Fatal("loop at start")
		}
		if save, _ := s.progress(videoState{}, platformVideoState{Ready: true, Playing: true}, false, true); save {
			t.Fatal("overwrote progress on fallback")
		}
		if save, commit := s.progress(videoState{}, ack, false, false); !save || !commit {
			t.Fatal("did not restore checkpoint")
		}
	}
}

func TestOfflinePlaybackRetryBounds(t *testing.T) {
	for _, duration := range []time.Duration{
		2500 * time.Millisecond, 5500 * time.Millisecond, 10500 * time.Millisecond,
		13 * time.Second, 13*time.Second + time.Millisecond, 20 * time.Second, 2 * time.Hour,
	} {
		minimum := time.Duration(0)
		if duration > 13*time.Second {
			minimum = duration - 10500*time.Millisecond
		}
		for _, target := range []time.Duration{time.Second, duration / 2, duration - time.Millisecond} {
			guard := newOfflineTailSeek(target, false)
			to := target
			for i := 0; ; i++ {
				next, ok := guard.fallback(to, duration)
				if !ok {
					break
				}
				if i >= 3 || next >= to || next < minimum {
					t.Fatalf("duration %v target %v retry %d: %v -> %v", duration, target, i+1, to, next)
				}
				to = next
			}
			if to != min(target, minimum) {
				t.Fatalf("duration %v target %v stopped at %v", duration, target, to)
			}
		}
	}
}

func TestOfflinePlaybackFirstSecond(t *testing.T) {
	now := time.Now()
	const target = time.Second
	for _, duration := range []time.Duration{1120 * time.Millisecond, 1960 * time.Millisecond, 12 * time.Second} {
		for _, position := range []time.Duration{0, 5 * time.Millisecond, 50 * time.Millisecond} {
			s := newOfflineTailSeek(target, true)
			tick := platformVideoState{Ready: true, Position: position, Duration: duration}
			if s.retryNeeded(now, true, tick, target, duration) || s.landed(position, target, true) {
				t.Fatal("accepted a zero-frame acknowledgement", duration, position)
			}
			tick.Ended = true
			if !s.retryNeeded(now.Add(10*time.Millisecond), true, tick, target, duration) {
				t.Fatal("lost immediate end", duration, position)
			}
			if to, ok := s.fallback(target, duration); !ok || to != 0 {
				t.Fatal("expected restart", to)
			}
			if _, ok := s.fallback(0, duration); ok {
				t.Fatal("repeated restart")
			}
			tick.Ended = false
			if accepted, _ := s.progress(videoState{}, tick, false, true); accepted {
				t.Fatal("replaced saved progress")
			}
			tick.Position = target
			if accepted, commit := s.progress(videoState{}, tick, false, false); !accepted || !commit {
				t.Fatal("missed catch-up")
			}
		}
	}
	const duration = 1960 * time.Millisecond
	zero := platformVideoState{Ready: true, Duration: duration}
	end := platformVideoState{Ready: true, Duration: duration, Ended: true}
	s := newOfflineTailSeek(target, true)
	s.retryNeeded(now, true, zero, target, duration)
	playing := platformVideoState{Ready: true, Playing: true, Position: target, Duration: duration}
	if s.retryNeeded(now, true, playing, target, duration) || !s.landed(target, target, true) {
		t.Fatal("valid landing rejected")
	}
	if s.retryNeeded(now, true, end, target, duration) {
		t.Fatal("stale reset triggered retry")
	}
	s.retryNeeded(now, true, zero, target, duration)
	if s.retryNeeded(now.Add(320*time.Millisecond), true, end, target, duration) {
		t.Fatal("replayed real completion at 3x")
	}
	for _, to := range []time.Duration{0, offlineResetWindow, duration} {
		s = newOfflineTailSeek(to, false)
		s.retryNeeded(now, true, zero, to, duration)
		if s.retryNeeded(now, true, end, to, duration) {
			t.Fatal("ignored explicit seek", to)
		}
	}
}

func TestOfflinePlaybackPausedShortClip(t *testing.T) {
	now := time.Now()
	const duration = 1960 * time.Millisecond
	for _, ms := range []time.Duration{0, 1, 30, 50, 51, 800, 1960} {
		to := ms * time.Millisecond
		want := to
		if ms <= 50 {
			want = 0
		}
		if got := offlineSeekTarget(to, duration); got != want {
			t.Fatal("short seek", to, got)
		}
		if offlineSeekTarget(to, to) != to {
			t.Fatal("explicit completion changed", to)
		}
	}
	for _, target := range []time.Duration{0, 800 * time.Millisecond, time.Second, duration} {
		landed := platformVideoState{Ready: true, Position: target, Duration: duration}
		s := newOfflineTailSeek(target, false)
		s.pausedLanding(landed, target, duration)
		s.resume(now, landed, duration)
		landed.Playing = true
		if s.retryNeeded(now, false, landed, target, duration) {
			t.Fatal("unexpected retry on Play")
		}
		end := platformVideoState{Ready: true, Ended: true, Duration: duration}
		want := target != 0 && target != duration
		if s.retryNeeded(now.Add(5*time.Millisecond), false, end, target, duration) != want {
			t.Fatal("unexpected completion handling", target)
		}
	}
}

func TestOfflinePlaybackPausedTail(t *testing.T) {
	const duration = 20 * time.Second
	const target = 18800*time.Millisecond + 345*time.Microsecond
	now := time.Now()
	landed := platformVideoState{Ready: true, Duration: duration, Position: target.Truncate(time.Millisecond)}
	end := platformVideoState{Ready: true, Duration: duration, Ended: true, Position: time.Millisecond}
	var guard offlineTailSeek
	guard.pausedLanding(landed, target, duration)
	if guard.retryNeeded(now, false, end, target, duration) {
		t.Fatal("retried before pressing play")
	}
	resume := now.Add(time.Hour)
	guard.resume(resume, landed, duration)
	playing := landed
	playing.Playing = true
	if guard.retryNeeded(resume, false, playing, target, duration) {
		t.Fatal("retried on mygo Play acknowledgement")
	}
	if !guard.retryNeeded(resume.Add(3*time.Millisecond), false, end, target, duration) {
		t.Fatal("lost a confirmed paused seek after resuming")
	}
	if guard.retryNeeded(resume.Add(5*time.Millisecond), false, end, target, duration) {
		t.Fatal("retried a duplicate completion")
	}
	// A retry's Play may acknowledge the new target before SeekComplete
	// reports the same near-zero failure on a longer GOP.
	guard = offlineTailSeek{}
	guard.watchPlay(now, target, duration)
	if guard.retryNeeded(now, true, playing, target, duration) {
		t.Fatal("early retry")
	}
	playing.Position = 0
	if guard.retryNeeded(now, false, playing, target, duration) || !guard.retryNeeded(now.Add(5*time.Millisecond), false, end, target, duration) {
		t.Fatal("lost next fallback")
	}
	for _, tt := range []struct {
		name                                 string
		target, position, delay, endPosition time.Duration
		advance                              bool
	}{
		{"normal completion", target, landed.Position, time.Second, 0, false},
		{"decoder reached duration", target, landed.Position, time.Millisecond, duration, false},
		{"progress before completion", target, landed.Position, time.Millisecond, 0, true},
		{"stale position", target, 18 * time.Second, time.Millisecond, 0, false},
		{"explicit end", duration, duration, time.Millisecond, 0, false},
		{"outside tail", 8 * time.Second, 8 * time.Second, time.Millisecond, 0, false},
		{"fast playback near end", duration - 120*time.Millisecond, duration - 120*time.Millisecond, 40 * time.Millisecond, 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var s offlineTailSeek
			v := landed
			v.Position = tt.position
			s.pausedLanding(v, tt.target, duration)
			s.resume(now, v, duration)
			if tt.advance {
				v.Playing = true
				v.Position += time.Millisecond
				if s.retryNeeded(now, false, v, tt.target, duration) {
					t.Fatal("retried on progress")
				}
			}
			e := end
			e.Position = tt.endPosition
			if s.retryNeeded(now.Add(tt.delay), false, e, tt.target, duration) {
				t.Fatal("unexpected replay")
			}
		})
	}
}

func TestAndroidSeekEndMatches(t *testing.T) {
	end := 120 * time.Second
	for _, position := range []time.Duration{0, end} {
		for _, duration := range []time.Duration{0, end} {
			event := platformVideoState{Ended: true, Position: position, Duration: duration}
			for _, target := range []time.Duration{0, 40 * time.Second, end - time.Second, end} {
				got, ok := resolveAndroidSeekEnd(event, target, end)
				if ok != (target >= end-time.Second) || ok && got.Duration != end {
					t.Errorf("position=%v duration=%v target=%v got=%v accepted=%v", position, duration, target, got.Duration, ok)
				}
			}
		}
	}
	event := platformVideoState{Ended: true, Position: 40 * time.Second}
	if _, ok := resolveAndroidSeekEnd(event, event.Position, end); ok {
		t.Fatal("stale EOF at rewind position accepted")
	}
	if _, ok := resolveAndroidSeekEnd(event, event.Position, 0); !ok {
		t.Fatal("position fallback lost without a known duration")
	}
	event.Duration = end + 10*time.Second
	if _, ok := resolveAndroidSeekEnd(event, end, end); ok {
		t.Fatal("cached duration overrode newer duration")
	}
}

func TestAndroidResumeGate(t *testing.T) {
	r := androidSourceRecovery{position: 76, generation: 2}
	if r.observe(2, videoState{Ready: true, DurationMS: 120000}) || r.position != 76 {
		t.Fatal("unconfirmed zero overwrote progress")
	}
	if !r.observe(2, videoState{Ready: true, Ended: true, Checkpoint: true}) || r.position != 76 {
		t.Fatal("end without duration should allow auto-next and keep resume position")
	}
	if !r.observe(2, videoState{Ready: true, DurationMS: 120000, Checkpoint: true}) || r.position != 0 {
		t.Fatal("explicit restart must update progress")
	}
	for _, position := range []time.Duration{0, 3 * time.Second, 30 * time.Second, 90 * time.Second} {
		if androidSeekLanded(position, 76*time.Second, true) {
			t.Fatal("accepted stale tick", position)
		}
	}
	if !androidSeekLanded(76*time.Second, 76*time.Second, true) || androidSeekLanded(0, time.Second, true) || !androidSeekLanded(0, 0, false) {
		t.Fatal("resume or explicit restart")
	}
}

func TestAndroidSeasonAndUnknownYear(t *testing.T) {
	a := searchResult{Title: "剧名 第二季", Year: "unknown", DoubanID: 123, Source: "a", ID: "1", routeEpisode: "第02集"}
	b := searchResult{Title: "剧名第二季", Year: "2025", DoubanID: 123, Source: "b", ID: "1"}
	if !sameAndroidTitle(a, b) || len(androidSourceCandidates(a, 1, []searchResult{b})) != 1 {
		t.Fatal("ordinary summary with no episodes must be resolved")
	}
	b.EpisodeTitles = []string{"1", "EP02"}
	if !sameEpisode(a, b, 1) {
		t.Fatal("episode formatting")
	}
	b.EpisodeTitles[1] = "第1集"
	if sameEpisode(a, b, 1) {
		t.Fatal("swapped episode")
	}
	b.Title = "剧名第一季"
	if sameAndroidTitle(a, b) {
		t.Fatal("different season")
	}
	b.Title = a.Title
	b.DoubanID = 0
	if sameAndroidTitle(a, b) {
		t.Fatal("unknown year by title alone")
	}
	a.DoubanID = 0
	if identifiable(historyIdentity(a, []searchResult{b})) {
		t.Fatal("unrelated metadata")
	}
	b.Source = a.Source
	if !identifiable(historyIdentity(a, []searchResult{b})) {
		t.Fatal("same source metadata")
	}
}

func TestAndroidManualSeekAcrossQualityChange(t *testing.T) {
	h := &androidRecoveryHooks{}
	const duration = 120 * time.Second
	const intro = 15 * time.Second
	if to, manual := h.initialSeek(76, intro, duration); manual || to != 76*time.Second {
		t.Fatal("lost saved position", to)
	}
	if to, manual := h.initialSeek(0, intro, duration); manual || to != intro {
		t.Fatal("missing automatic intro skip", to)
	}
	for _, target := range []time.Duration{95 * time.Second, 4200 * time.Millisecond, 0} {
		h.pendingSeek = &target
		got, manual := h.initialSeek(76, intro, duration)
		if !manual || got != target || h.switchPosition(76) != int64(target/time.Second) {
			t.Fatal("old position won", got, target)
		}
	}
	long := 130 * time.Second
	h.pendingSeek = &long
	if to, _ := h.initialSeek(76, intro, duration); to != duration-time.Second {
		t.Fatal("outside timeline", to)
	}
	h.requestManualSeek(duration, long)
	if to, manual := h.initialSeek(76, intro, duration); !manual || to != duration-time.Second {
		t.Fatal("interior seek became end of shorter rendition", to)
	}
	h.requestManualSeek(duration, duration)
	if to, manual := h.initialSeek(76, intro, duration); !manual || to != duration {
		t.Fatal("explicit seek to end changed", to)
	}
	h.pendingSeek = nil
	if h.switchPosition(23) != 23 {
		t.Fatal("confirmed seek not used")
	}
	var other *androidRecoveryHooks
	if to, manual := other.initialSeek(76, intro, duration); manual || to != 76*time.Second || other.switchPosition(76) != 76 {
		t.Fatal("unrelated player affected")
	}
}

func TestAndroidManualSkipOverride(t *testing.T) {
	const intro = 15 * time.Second
	const outro = 20 * time.Second
	const duration = 120 * time.Second
	h := &androidRecoveryHooks{}
	if h.effectiveOutro(outro, duration) != outro {
		t.Fatal("ordinary playback lost outro skip")
	}
	h.requestManualSeek(duration-outro, duration)
	h.pendingSeek = nil
	if h.effectiveOutro(outro, duration) != 0 || h.effectiveOutro(outro, duration+5*time.Second) != 0 {
		t.Fatal("manual outro selection lost after seek or quality change")
	}
	h.requestManualSeek(45*time.Second, duration)
	if h.effectiveOutro(outro, duration) != outro {
		t.Fatal("returning to main content did not restore skip")
	}
	h.requestManualSeek(3*time.Second, duration)
	h.pendingSeek = nil
	if to, manual := h.initialSeek(6, intro, duration); manual || to != 6*time.Second {
		t.Fatal("quality change skipped manually selected intro", to)
	}
	if h.effectiveOutro(outro, duration) != outro {
		t.Fatal("intro seek disabled outro skip")
	}
	next := &androidRecoveryHooks{}
	if to, _ := next.initialSeek(0, intro, duration); to != intro || next.effectiveOutro(outro, duration) != outro {
		t.Fatal("explicit seek leaked into next episode")
	}
	var plain *androidRecoveryHooks
	if plain.effectiveOutro(outro, duration) != outro {
		t.Fatal("unrelated player affected")
	}
}
