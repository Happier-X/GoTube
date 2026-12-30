package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type recoveryHarness struct {
	*androidRecoverySession
	updates chan func()
	view    androidPlayAttempt
}

func newRecoveryHarness(t *testing.T, handler updateRoundTrip) *recoveryHarness {
	t.Helper()
	page, cancel := context.WithCancel(t.Context())
	c := newAPIClient("https://site.example", "test")
	c.http = &http.Client{Transport: handler}
	item := searchResult{Title: "剧", Year: "2026", Source: "a", ID: "1"}
	h := &recoveryHarness{updates: make(chan func(), 64)}
	h.androidRecoverySession = &androidRecoverySession{
		index: 1, position: 76,
		page: page, client: c, identity: item, original: item,
		active: func() bool { return true }, visible: func() bool { return true },
		post: func(fn func()) { h.updates <- fn }, show: func(v androidPlayAttempt) { h.view = v },
	}
	t.Cleanup(func() { cancel(); h.close() })
	return h
}
func (h *recoveryHarness) until(t *testing.T, limit time.Duration, done func() bool) {
	t.Helper()
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for !done() {
		select {
		case fn := <-h.updates:
			fn()
		case <-timer.C:
			t.Fatalf("timeout: %+v, failures %v", h.view, h.failures)
		}
	}
}
func recoveryItem(source string) searchResult {
	return searchResult{Title: "剧", Year: "2026", ID: "1", Source: source}
}
func playable(source string) *http.Response {
	return updateResponse(200, fmt.Sprintf(`{"title":"剧","year":"2026","episodes":["https://cdn.example/one","https://cdn.example/%s"]}`, source))
}

func TestTVBoxEpisodeConcurrentResolution(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const route = "/api/tvbox/play?key=tvbox%3Aa&sourceId=1&episodeIndex="
		item := recoveryItem("a")
		item.Episodes = []string{route + "0", route + "1"}
		initial := &watchDetail{detail: item}
		hold := make(chan struct{})
		c := newAPIClient("https://site.example", "test")
		c.http.Transport = updateRoundTrip(func(req *http.Request) (*http.Response, error) {
			slot := req.URL.Query().Get("episodeIndex")
			if slot == "0" {
				<-hold
			}
			return updateResponse(200, fmt.Sprintf(`{"url":"https://cdn.example/%[1]s.mp4","qualities":[{"name":"高清","url":"https://cdn.example/%[1]s-hd.mp4"}]}`, slot)), nil
		})
		slow := make(chan androidResolved, 1)
		go func() {
			slow <- c.resolvePlayback(t.Context(), item, item, 0, false, false, initial)
		}()
		synctest.Wait()
		next := c.resolvePlayback(t.Context(), item, item, 1, false, false, initial)
		close(hold)
		first := <-slow
		for index, result := range []androidResolved{first, next} {
			base := fmt.Sprintf("https://cdn.example/%d", index)
			q := result.detail.qualities[index]
			if result.problem != "" || result.providerEpisode != index+1 || result.media != base+".mp4" ||
				len(q) != 1 || q[0].URL != base+"-hd.mp4" || len(result.detail.qualities) != 1 {
				t.Fatalf("wrong resolution at %d: %v %v %v", index, result.problem, result.media, q)
			}
			other := 1 - index
			if result.detail.Episodes[other] != fmt.Sprintf("%s%d", route, other) ||
				initial.detail.Episodes[index] != fmt.Sprintf("%s%d", route, index) {
				t.Fatal("late response overwrote another player's links")
			}
		}
	})
}

func TestRecoveryStreamingRace(t *testing.T) {
	// Real elapsed time with a gated SSE tail, no server or external network.
	var active, peak atomic.Int32
	loser := make(chan struct{})
	tail := make(chan struct{})
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == "/api/search/ws" {
			reader, writer := io.Pipe()
			go func() {
				defer writer.Close()
				time.Sleep(60 * time.Millisecond)
				fmt.Fprintln(writer, `data: {"type":"source_result","results":[{"source":"b","id":"1","title":"剧","year":"2026"},{"source":"b","id":"1","title":"剧","year":"2026"},{"source":"c","id":"1","title":"剧","year":"2026"},{"source":"d","id":"1","title":"剧","year":"2026"}]}`)
				time.Sleep(40 * time.Millisecond)
				fmt.Fprintln(writer, `data: {"type":"source_result","results":[{"source":"e","id":"1","title":"剧","year":"2026"},{"source":"f","id":"1","title":"剧","year":"2026"}]}`)
				<-req.Context().Done()
				close(tail)
			}()
			return &http.Response{StatusCode: 200, Body: reader, Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
		}
		if req.URL.Path != "/api/source-detail" {
			t.Errorf("unexpected %s", req.URL.Path)
			return updateResponse(404, ""), nil
		}
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		switch req.URL.Query().Get("source") {
		case "a":
			return playable("same"), nil
		case "b":
			return updateResponse(500, ""), nil
		case "c":
			return updateResponse(200, `{"episodes":["https://cdn.example/one"]}`), nil
		case "d":
			return playable("same"), nil
		case "e":
			<-req.Context().Done()
			close(loser)
			return nil, req.Context().Err()
		case "f":
			time.Sleep(40 * time.Millisecond)
			return playable("good"), nil
		}
		return updateResponse(404, ""), nil
	})
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil })
	start := time.Now()
	h.failed(*h.view.detail, "解码失败")
	h.until(t, 2*time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	elapsed := time.Since(start)
	if elapsed < 140*time.Millisecond || h.view.media != "https://cdn.example/good" || h.position != 76 || peak.Load() != 2 || len(h.failures) != 4 {
		t.Fatalf("%v %+v peak %d failures %v", elapsed, h.view, peak.Load(), h.failures)
	}
	h.quiet()
	for _, ch := range []chan struct{}{loser, tail} {
		select {
		case <-ch:
		case <-time.After(time.Second):
			t.Fatal("request not canceled")
		}
	}
	t.Logf("error to valid URL %v (140ms injected, SSE still open), peak detail concurrency %d", elapsed, peak.Load())
}

func TestRecoveryAdaptiveBackup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		primary sourceSpeed
		want    time.Duration
	}{
		{"failed", sourceSpeed{Failed: true}, 300 * time.Millisecond},
		{"stalled", sourceSpeed{Start: time.Second, Stalls: 1}, 600 * time.Millisecond},
		{"slow", sourceSpeed{Start: 5 * time.Second, Plays: 2}, 600 * time.Millisecond},
		{"single-sample", sourceSpeed{Start: 5 * time.Second, Plays: 1}, androidHedgeAfter},
		{"healthy", sourceSpeed{Start: time.Second, Plays: 4}, androidHedgeAfter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
					switch req.URL.Query().Get("source") {
					case "a":
						<-req.Context().Done()
						return nil, req.Context().Err()
					case "b":
						return playable("b"), nil
					default:
						t.Error("unexpected request", req.URL)
						return updateResponse(500, ""), nil
					}
				})
				tc.primary.Updated, tc.primary.LastStall = start, start
				h.client.speeds = sourceSpeeds{"a": tc.primary, "b": {Start: time.Second, Updated: start, Plays: 4}}
				h.seed = []searchResult{recoveryItem("b")}
				h.start(false)
				h.until(t, 2*time.Second, func() bool { return h.view.detail != nil })
				if h.view.detail.Source != "b" || time.Since(start) != tc.want || h.position != 76 || h.index != 1 {
					t.Fatal(h.view.detail.Source, time.Since(start), h.position, h.index)
				}
			})
		})
	}
}

func TestEarlyBackupFailureDoesNotStartAnotherEarlyRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var early atomic.Int32
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.Query().Get("source") {
			case "a":
				<-req.Context().Done()
				return nil, req.Context().Err()
			case "b":
				if time.Since(start) == 300*time.Millisecond {
					early.Add(1)
				}
				return updateResponse(200, `{"title":"另一部","year":"2026","episodes":["https://cdn.example/a","https://cdn.example/b"]}`), nil
			case "c":
				return playable("c"), nil
			default:
				t.Error("unexpected discovery", req.URL)
				return updateResponse(500, ""), nil
			}
		})
		h.client.speeds = sourceSpeeds{"a": {Updated: start, Failed: true}, "b": {Start: time.Second, Updated: start, Plays: 4}}
		h.seed = []searchResult{recoveryItem("b"), recoveryItem("c")}
		h.start(false)
		h.until(t, 2*time.Second, func() bool { return h.view.detail != nil })
		if early.Load() != 1 || h.view.detail.Source != "c" || time.Since(start) != androidHedgeAfter {
			t.Fatal(early.Load(), time.Since(start))
		}
	})
}

func TestAddressTimeoutOnlyPenalizesFullActiveAttempt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/search/ws" {
				resp := updateResponse(200, "data: {\"type\":\"complete\"}\n\n")
				resp.Header.Set("Content-Type", "text/event-stream")
				return resp, nil
			}
			<-req.Context().Done()
			return nil, req.Context().Err()
		})
		h.seed = []searchResult{recoveryItem("b")}
		h.start(false)
		h.until(t, 15*time.Second, func() bool { return h.view.failed })
		for _, source := range []string{"a", "b"} {
			if !h.client.speeds[source].Failed {
				t.Fatal("timeout not recorded", source, h.client.speeds)
			}
		}
		start := time.Now()
		short, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		<-short.Done()
		h.recordAddressTimeout(short, recoveryItem("short"), start)
		other, stop := context.WithTimeout(t.Context(), androidSourceTimeout)
		defer stop()
		h.client.switchNetwork("wifi")
		<-other.Done()
		h.recordAddressTimeout(other, recoveryItem("other"), start)
		if len(h.client.speeds) != 0 || len(h.client.otherSpeeds[""]) != 2 {
			t.Fatal("partial or cross-network sample")
		}
	})
}

func TestRecoverySlowFetchAndDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/search/ws" {
				if time.Since(start) != androidHedgeAfter {
					t.Error("early or late discovery", time.Since(start))
				}
				resp := updateResponse(200, "data: {\"type\":\"source_result\",\"results\":[{\"source\":\"b\",\"title\":\"剧\",\"year\":\"2026\",\"id\":\"1\"}]}\n\ndata: {\"type\":\"complete\"}\n")
				resp.Header.Set("Content-Type", "text/event-stream")
				return resp, nil
			}
			if req.URL.Query().Get("source") == "a" {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return playable("b"), nil
		})
		h.start(false)
		h.until(t, 10*time.Second, func() bool { return h.view.detail != nil })
		if time.Since(start) != androidHedgeAfter || h.view.detail.Source != "b" {
			t.Fatal("address timeout", time.Since(start))
		}
		h.until(t, androidRecoveryLimit, func() bool { return h.view.failed })
		if time.Since(start) != 30*time.Second || !strings.Contains(h.view.message, "上限") {
			t.Fatal(time.Since(start), h.view)
		}
	})
}

func TestRecoveryHealthyAndCache(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			calls.Add(1)
			if req.URL.Path != "/api/source-detail" {
				t.Error("unnecessary search", req.URL)
			}
			return playable(req.URL.Query().Get("source")), nil
		})
		h.seed = []searchResult{recoveryItem("b")}
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
		h.quiet()
		time.Sleep(time.Minute)
		if calls.Load() != 1 || len(h.updates) > 0 {
			t.Fatal("healthy playback did work")
		}
		render := h.show
		var frames []androidPlayAttempt
		h.show = func(v androidPlayAttempt) {
			frames = append(frames, v)
			render(v)
		}
		h.warm()
		if len(frames) != 0 {
			t.Fatal("background lookup interrupted playback")
		}
		h.failed(*h.view.detail, "error")
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
		if len(frames) != 2 || frames[0].message != "正在缓冲…" || frames[1].message != "" {
			t.Fatalf("unexpected recovery frames: %+v", frames)
		}
		if h.view.detail.Source != "b" || calls.Load() != 2 {
			t.Fatal("cache was not reused")
		}
		h.quiet()
	})
}

func TestRecoveryCanceledAndLateDetail(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Query().Get("source") == "a" {
				return playable("a"), nil
			}
			<-req.Context().Done()
			return playable("late"), nil
		})
		h.seed = []searchResult{recoveryItem("b")}
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
		h.failed(*h.view.detail, "error")
		synctest.Wait()
		h.finish("手动接管")
		h.start(true)
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
		synctest.Wait()
		for len(h.updates) > 0 {
			(<-h.updates)()
		}
		if h.view.detail.Source != "a" || !h.disabled {
			t.Fatal("stale response took over")
		}
		h.failed(*h.view.detail, "error")
		if !h.view.failed || h.waiting {
			t.Fatal("manual choice was overridden")
		}
	})
}

func TestRecoverySpecialScopeFallback(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.scope = &sourceScope{}
	keys := []string{"a", "b"}
	c.scope.keys.Store(&keys)
	c.scope.until.Store(time.Now().Add(time.Minute).Unix())
	c.http.Transport = updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("special") != "1" {
			t.Error("missing scope")
		}
		if _, err := req.Cookie("special_source"); err != nil {
			t.Error(err)
		}
		if req.URL.Path == "/api/search/ws" {
			return updateResponse(404, ""), nil
		}
		return updateResponse(200, `{"results":[{"source":"b"},{"source":"ordinary"}]}`), nil
	})
	var got []searchResult
	err := c.discoverAndroid(t.Context(), recoveryItem("a"), 0, true, func(_ searchResult, batch []searchResult) { got = append(got, batch...) })
	if err != nil || len(got) != 1 || got[0].Source != "b" {
		t.Fatal(got, err)
	}
	c.scope.until.Store(0)
	if c.inPlaybackScope("b", true) || c.inPlaybackScope("b", false) || c.inPlaybackScope("directplay", false) {
		t.Fatal("invalid source scope")
	}
}

func TestRecoverySlowCacheAndOldHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case "/api/detail":
				time.Sleep(time.Second)
				return updateResponse(200, `{"title":"剧","year":"2026"}`), nil
			case "/api/search/ws":
				if time.Since(start) > 500*time.Millisecond {
					t.Error("search blocked by metadata")
				}
				return updateResponse(404, ""), nil
			case "/api/search":
				return updateResponse(200, `{"results":[{"source":"c","title":"剧","year":"2026","id":"1"}]}`), nil
			}
			switch req.URL.Query().Get("source") {
			case "a":
				return updateResponse(500, ""), nil
			case "b":
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return playable("c"), nil
		})
		h.identity.Year = "unknown"
		h.start(false)
		h.until(t, 2*time.Second, func() bool { return h.view.detail != nil })
		if h.view.detail.Source != "c" || time.Since(start) != time.Second {
			t.Fatal(h.view, time.Since(start))
		}
		h.quiet()
		h.identity = h.original
		h.seed = []searchResult{recoveryItem("b")}
		start = time.Now()
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
		if h.view.detail.Source != "c" || time.Since(start) != 500*time.Millisecond {
			t.Fatal("slow cache", h.view, time.Since(start))
		}
		h.quiet()
	})
}

func TestStartRaceKeepsPrimaryAndRespectsManual(t *testing.T) {
	for _, manual := range []bool{true, false} {
		synctest.Test(t, func(t *testing.T) {
			var backup atomic.Int32
			canceled := make(chan struct{})
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Query().Get("source") == "a" {
					time.Sleep(androidHedgeAfter + 100*time.Millisecond)
					return playable("a"), nil
				}
				backup.Add(1)
				<-req.Context().Done()
				close(canceled)
				return playable("b"), nil
			})
			h.seed = []searchResult{recoveryItem("b")}
			h.client.speeds = sourceSpeeds{"a": {Updated: time.Now(), Failed: true}, "b": {Updated: time.Now(), Start: time.Second, Plays: 3}}
			h.start(manual)
			h.until(t, 2*time.Second, func() bool { return h.view.detail != nil })
			h.quiet()
			synctest.Wait()
			for len(h.updates) > 0 {
				(<-h.updates)()
			}
			if h.view.detail.Source != "a" || h.alternates != 0 || h.client.speeds["b"].Failed {
				t.Fatal("primary displaced")
			}
			if manual && backup.Load() != 0 {
				t.Fatal("manual selection was raced")
			}
			if !manual {
				select {
				case <-canceled:
				default:
					t.Fatal("did not cancel backup")
				}
			}
		})
	}
}

func TestSkipPrefetchSharedAndUpdated(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	var calls atomic.Int32
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return updateResponse(200, `{"enable":true,"intro_time":17}`), nil
	})
	for range 2 {
		if got := c.videoSkip(t.Context(), "a", "1"); got == nil || got.Intro != 17 {
			t.Fatal(got)
		}
	}
	c.rememberSkip("a", "1", &skipConfig{Enable: true, Intro: 25})
	if got := c.videoSkip(t.Context(), "a", "1"); got == nil || got.Intro != 25 || calls.Load() != 1 {
		t.Fatal(got, calls.Load())
	}
}

func TestNativePluginRecoveryKeepsEpisodeAndPosition(t *testing.T) {
	bad := scanSite("a", "a")
	bad.Plugin.Spider = "FailGuard"
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/search/ws":
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: {\"type\":\"source_result\",\"results\":[{\"source\":\"good\",\"id\":\"1\",\"title\":\"剧\",\"year\":\"2026\"}]}\n\ndata: {\"type\":\"complete\"}\n\n"))}, nil
		case "/api/source-detail":
			if req.URL.Query().Get("source") == "good" {
				return playable("second"), nil
			}
		}
		t.Errorf("unexpected remote request %s", req.URL.Path)
		return updateResponse(404, ""), nil
	})
	h.original = recoveryItem(bad.Key)
	h.identity = h.original
	h.client.direct = newDirectCatalog()
	h.client.direct.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		return "", spiderIssue("native")
	}
	if h.client.installPlanLocked(cmsPlan{Version: 2, Total: 1, Server: true, Sources: []cmsSite{bad}}) == nil {
		t.Fatal("missing plan")
	}
	h.start(false)
	h.until(t, 3*time.Second, func() bool { return h.view.failed || h.view.detail != nil })
	if h.view.media != "https://cdn.example/second" || h.position != 76 || h.index != 1 {
		t.Fatal(h.view, h.index, h.position, h.failures)
	}
}

func TestAlternateSearchTimeoutRefresh(t *testing.T) {
	for _, mode := range []string{"empty", "already shown", "manual refresh", "forbidden", "cancelled", "still slow", "partial"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				calls++
				if calls == 2 {
					if req.URL.Query().Get("refresh") != "1" {
						t.Fatal("retry did not bypass empty cache")
					}
					if mode == "empty" {
						resp := updateResponse(200, manualBatch+"\n"+`data: {"type":"complete"}`)
						resp.Header.Set("Content-Type", "text/event-stream")
						return resp, nil
					}
				}
				switch mode {
				case "forbidden":
					return updateResponse(403, ""), nil
				case "cancelled":
					cancel()
				case "partial":
					resp := updateResponse(200, "")
					resp.Header.Set("Content-Type", "text/event-stream")
					reader, writer := io.Pipe()
					resp.Body = reader
					go func() {
						fmt.Fprintln(writer, manualBatch)
						writer.CloseWithError(context.DeadlineExceeded)
					}()
					return resp, nil
				}
				return nil, context.DeadlineExceeded
			})
			count := 0
			err := h.client.streamAlternates(ctx, h.original, 1, false, mode == "manual refresh", mode != "already shown", time.Second, func(rows []searchResult) { count += len(rows) })
			want := 1
			if mode == "empty" || mode == "still slow" {
				want = 2
			}
			if calls != want || mode == "empty" && (err != nil || count == 0) || mode == "partial" && count == 0 {
				t.Fatal(calls, count, err)
			}
		})
	}
}

func TestManualSwitchFallsBackOnlyBeforeFirstFrame(t *testing.T) {
	for _, mode := range []string{"failed", "disabled", "changed episode", "started", "wrong target"} {
		t.Run(mode, func(t *testing.T) {
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/api/source-detail" {
					t.Errorf("unexpected request %s", req.URL.Path)
					return updateResponse(404, ""), nil
				}
				return playable(req.URL.Query().Get("source")), nil
			})
			previous := recoveryItem("working")
			chosen := h.original
			index := h.index
			switch mode {
			case "disabled":
				h.disableAuto = true
			case "changed episode":
				index++
			case "wrong target":
				chosen.ID = "another"
			}
			h.client.rememberSwitch(previous, chosen, index)
			h.start(true)
			h.until(t, time.Second, func() bool { return h.view.detail != nil })
			if h.view.detail.Source != "a" || !h.disabled || h.client.pendingSwitch != nil {
				t.Fatal("manual source did not get first attempt")
			}
			if mode == "started" {
				h.previousSource = nil
			}
			h.failed(*h.view.detail, "未能起播")
			if mode != "failed" {
				if !h.view.failed || h.waiting {
					t.Fatal("manual choice overridden")
				}
				return
			}
			h.until(t, time.Second, func() bool { return h.view.failed || h.view.detail != nil })
			if h.view.media != "https://cdn.example/working" || h.index != 1 || h.position != 76 || h.previousSource != nil {
				t.Fatal(h.view, h.index, h.position, h.failures)
			}
		})
	}
}

func TestRecoveryReorderedEpisode(t *testing.T) {
	for _, lazy := range []bool{true, false} {
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path != "/api/source-detail" {
				t.Error(req.URL.Path)
			}
			if req.URL.Query().Get("source") == "a" {
				return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/first","https://cdn.example/second"],"episodes_titles":["第1集","第2集"]}`), nil
			}
			wanted := "2"
			if lazy {
				wanted = ""
			}
			if got := req.URL.Query().Get("episodeIndex"); got != wanted {
				t.Errorf("slot %q want %q", got, wanted)
			}
			return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/four","https://cdn.example/three","https://cdn.example/two","https://cdn.example/one"],"episodes_titles":["EP04","EP03","EP02","EP01"]}`), nil
		})
		h.client.playbackSettings = &deviceStore{dir: t.TempDir()}
		other := recoveryItem("b")
		if !lazy {
			other.Episodes = []string{"4", "3", "2", "1"}
			other.EpisodeTitles = []string{"4", "3", "2", "1"}
		}
		h.seed = []searchResult{other}
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
		from := *h.view.detail
		h.failed(from, "error")
		h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
		if h.view.media != "https://cdn.example/two" || h.position != 76 || h.index != 2 || h.identity.Source != "b" {
			t.Fatal(lazy, h.view, h.position, h.index, h.identity)
		}
		to := *h.view.detail
		if len(androidManualSources(from, 1, []searchResult{to})) != 1 || sourceEpisodeIndex(to, from, 2) != 1 {
			t.Fatal("manual switch back")
		}
		h.client.rememberSwitch(from, to, 1)
		if h.client.pendingSwitch == nil || h.client.pendingSwitch.index != 2 {
			t.Fatal("wrong rollback slot")
		}
		h.quiet()
	}
}
func TestRecoveryWinningSlot(t *testing.T) {
	h := newRecoveryHarness(t, nil)
	h.tried, h.media = map[string]bool{}, map[string]bool{}
	// A later primary detail update must not change the slot that was
	// actually resolved by the winning request.
	h.identity.EpisodeTitles = []string{"1", "3", "2"}
	d := recoveryItem("b")
	d.EpisodeTitles = []string{"3", "2", "1"}
	d.Episodes = []string{"three", "two", "one"}
	h.mount(androidResolved{detail: d, media: "https://cdn.example/one", providerEpisode: 3}, true, time.Now())
	if h.index != 2 || h.identity.Source != "b" || h.position != 76 {
		t.Fatal(h.index, h.identity, h.position)
	}
}

func TestRecoverySkipsPreviewAfterDrive(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/source-detail" {
			t.Error(req.URL.Path)
		}
		switch req.URL.Query().Get("source") {
		case "a":
			return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://pan.quark.cn/s/demo"],"episodes_titles":["正片"]}`), nil
		case "b":
			return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/preview.mp4"],"episodes_titles":["预告片（国语）"]}`), nil
		default:
			return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/movie.mp4"],"episodes_titles":["HD"]}`), nil
		}
	})
	h.index = 0
	h.client.playbackSettings = &deviceStore{dir: t.TempDir()}
	h.seed = []searchResult{recoveryItem("b"), recoveryItem("c")}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.view.detail == nil || h.view.detail.Source != "c" || h.view.media != "https://cdn.example/movie.mp4" || h.position != 76 || h.index != 0 {
		t.Fatal(h.view, h.position, h.index, h.failures)
	}
	h.quiet()
}

func TestRecoveryRejectsShiftedUnnamedSlot(t *testing.T) {
	from, to := recoveryItem("a"), recoveryItem("b")
	from.Episodes = []string{"https://cdn.example/one", "https://cdn.example/two"}
	to.Episodes = []string{"https://cdn.example/preview", "https://cdn.example/one", "https://cdn.example/two"}
	to.EpisodeTitles = []string{"预告", "", ""}
	for _, titles := range [][]string{nil, {"1", "2"}} {
		from.EpisodeTitles = titles
		if sourceEpisodeIndex(from, to, 1) >= 0 || sourceEpisodeIndex(to, from, 1) >= 0 || len(androidManualSources(from, 1, []searchResult{to})) != 0 {
			t.Errorf("episode two and one treated as equivalent: %v", titles)
		}
	}
	to.EpisodeTitles = []string{"预告", "1", "2"}
	if got := sourceEpisodeIndex(from, to, 1); got != 2 {
		t.Errorf("explicit number lost: %d", got)
	}
	to.EpisodeTitles = []string{"", "", "花絮"}
	if got := sourceEpisodeIndex(from, to, 1); got != 1 {
		t.Errorf("trailing extra changed an earlier slot: %d", got)
	}
	from.EpisodeTitles, to.EpisodeTitles = []string{"预告", ""}, []string{"花絮", "", ""}
	if got := sourceEpisodeIndex(from, to, 1); got != 1 {
		t.Errorf("aligned unnamed slots: %d", got)
	}
}

func TestRecoveryRejectsBonusFallback(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	from, to := recoveryItem("a"), recoveryItem("b")
	from.Episodes = []string{"https://pan.quark.cn/s/demo"}
	to.Episodes = []string{"https://cdn.example/preview.mp4"}
	for _, pair := range [][2]string{
		{"正片", "预告片"}, {"", "花絮"}, {"HD", "EP01 预告"},
		{"预告", "高清"}, {"预告", "花絮"},
		{"正片", "01 预告"}, {"正片", "０２【花絮】"}, {"", "预告片（国语）"},
		{"正片", "Trailer [HD]"}, {"HD", "预告片【中字】"},
	} {
		from.EpisodeTitles, to.EpisodeTitles = []string{pair[0]}, []string{pair[1]}
		result := c.resolvePlayback(t.Context(), to, from, 0, true, false, &watchDetail{detail: to})
		if result.media != "" || result.problem == "" || len(androidManualSources(from, 0, []searchResult{to})) != 0 {
			t.Errorf("%q switched to %q: %q", pair[0], pair[1], result.media)
		}
	}
	for _, pair := range [][2]string{{"正片", "HD"}, {"预告", "预告"}, {"", "高清"}} {
		from.EpisodeTitles, to.EpisodeTitles = []string{pair[0]}, []string{pair[1]}
		result := c.resolvePlayback(t.Context(), to, from, 0, true, false, &watchDetail{detail: to})
		if result.media != to.Episodes[0] {
			t.Errorf("lost %q to %q: %s", pair[0], pair[1], result.problem)
		}
	}
	from.Episodes = append(from.Episodes, "https://cdn.example/two.mp4")
	to.Episodes = append(to.Episodes, "https://cdn.example/one.mp4")
	from.EpisodeTitles, to.EpisodeTitles = nil, []string{"预告", "第1集"}
	if got := sourceEpisodeIndex(from, to, 0); got != -1 {
		t.Errorf("unnamed episode matched preview at %d", got)
	}
	from.EpisodeTitles = []string{"EP01", "EP02"}
	if got := sourceEpisodeIndex(from, to, 0); got != 1 {
		t.Errorf("explicit episode should relocate, got %d", got)
	}
}

func TestRecoveryRejectsAmbiguousEpisode(t *testing.T) {
	from := recoveryItem("a")
	from.routeEpisode = "S02E03"
	to := recoveryItem("b")
	to.Episodes = []string{"1", "2"}
	to.EpisodeTitles = []string{"S02E03", "S01E03"}
	if sourceEpisodeIndex(from, to, 1) != 0 {
		t.Fatal("season mapping")
	}
	for _, titles := range [][]string{{"S01E03", "S01E04"}, {"S02E03", "S2E3"}, {"3", "2"}} {
		to.EpisodeTitles = titles
		if sourceEpisodeIndex(from, to, 1) >= 0 || len(androidManualSources(from, 1, []searchResult{to})) != 0 {
			t.Fatal(titles)
		}
	}
}

func TestHistoryRouteAfterNewRelease(t *testing.T) {
	calls := 0
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/api/source-detail" || req.URL.Query().Has("episodeIndex") {
			t.Error("stale slot sent to provider", req.URL)
		}
		return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/four","https://cdn.example/three","https://cdn.example/two","https://cdn.example/one"],"episodes_titles":["第4集","第3集","第2集","第1集"]}`), nil
	})
	h.client.playbackSettings = &deviceStore{dir: t.TempDir()}
	h.original.historyRoute = true
	h.original.routeEpisode = "EP02"
	h.identity = h.original
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if calls != 1 || h.index != 2 || h.position != 76 || h.view.media != "https://cdn.example/two" {
		t.Fatal(calls, h.index, h.position, h.view)
	}
	for _, titles := range [][]string{{"EP02", "EP02"}, {"EP03", "EP01"}, {"S02E02", "S01E02"}} {
		d := h.original
		d.Episodes = []string{"https://cdn.example/wrong", "https://cdn.example/wrong2"}
		d.EpisodeTitles = titles
		got := h.client.resolvePlayback(t.Context(), h.original, h.original, 1, false, false, &watchDetail{detail: d})
		if got.problem == "" || got.media != "" {
			t.Fatal("matched ambiguous episode", titles)
		}
	}
}

func TestSelectedEpisodeAfterRefresh(t *testing.T) {
	for _, proxy := range []bool{false, true} {
		calls := 0
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Path != "/api/source-detail" || calls > 2 {
				t.Error("unexpected request", req.URL)
			}
			q := req.URL.Query()
			if calls == 1 && q.Get("episodeIndex") != "1" || calls == 2 && q.Has("episodeIndex") {
				t.Error(q)
			}
			paths := ""
			if proxy {
				paths = `,"playbackUrls":["","/api/proxy-m3u8?url=https://cdn.example/three","",""]`
				if calls == 2 {
					paths = `,"playbackUrls":["","","/api/proxy-m3u8?url=https://cdn.example/two",""]`
				}
			}
			return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/four","https://cdn.example/three","https://cdn.example/two","https://cdn.example/one"],"episodes_titles":["第4集","第3集","第2集","第1集"]`+paths+"}"), nil
		})
		h.client.playbackSettings = &deviceStore{dir: t.TempDir()}
		h.original.routeEpisode = "EP02"
		h.identity = h.original
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
		want, n := "https://cdn.example/two", 1
		if proxy {
			want = "https://site.example/api/proxy-m3u8?url=" + want
			n = 2
		}
		if calls != n || h.index != 2 || h.position != 76 || h.view.media != want {
			t.Fatal(calls, h.index, h.position, h.view)
		}
		h.quiet()
	}
}

func TestPreloadTVBoxEpisodeMedia(t *testing.T) {
	identity := ""
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/source-detail":
			return updateResponse(200, `{`+identity+`"title":"剧","year":"2026","episodes":["https://cdn.example/one.m3u8","/api/tvbox/play?key=tvbox%3Aa&sourceId=1&episodeIndex=1"],"episodes_titles":["EP01","EP02"],"playbackUrls":["/api/proxy-m3u8?url=https://cdn.example/one.m3u8",""]}`), nil
		case "/api/tvbox/play":
			if req.URL.Query().Get("episodeIndex") != "1" {
				t.Error("unexpected episode", req.URL)
			}
			return updateResponse(200, `{"url":"https://cdn.example/two.m3u8","playbackUrl":"/api/proxy-m3u8?url=https://cdn.example/two.m3u8","qualities":[{"name":"高清","url":"https://cdn.example/two-hd.mp4"}]}`), nil
		default:
			t.Error("unexpected request", req.URL)
			return updateResponse(404, ""), nil
		}
	})
	item := h.original
	item.Episodes = []string{"one", "two"}
	item.EpisodeTitles = []string{"EP01", "EP02"}
	d, ok := h.client.preloadDetail(t.Context(), item, 1)
	if !ok || len(d.qualities[0]) != 0 || len(d.qualities[1]) != 1 || d.qualities[1][0].URL != "https://cdn.example/two-hd.mp4" {
		t.Fatal("preloaded quality mismatch", ok, d.qualities)
	}
	for i, name := range []string{"one", "two"} {
		if h.client.vodURL(&d, i) != h.client.base+"/api/proxy-m3u8?url=https://cdn.example/"+name+".m3u8" {
			t.Errorf("preload replaced the proxy for %s", name)
		}
	}
	for _, conflict := range []string{`"source":"other",`, `"id":"2",`} {
		identity = conflict
		if _, ok := h.client.preloadDetail(t.Context(), item, 1); ok {
			t.Fatal("preload accepted conflicting identity", conflict)
		}
	}
}

func TestPreloadRejectsShiftedSlot(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/source-detail" {
			t.Error("resolved wrong episode", req.URL)
		}
		return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/four","/api/tvbox/play?key=tvbox%3Aa&sourceId=1&episodeIndex=1","https://cdn.example/two","https://cdn.example/one"],"episodes_titles":["EP04","EP03","EP02","EP01"]}`), nil
	})
	d := h.original
	d.EpisodeTitles = []string{"3", "2", "1"}
	d.Episodes = []string{"three", "two", "one"}
	if _, ok := h.client.preloadDetail(t.Context(), d, 1); ok {
		t.Fatal("staged wrong episode")
	}
}

func TestPartialEpisodeRecoveryKeepsIdentity(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	item := recoveryItem("a")
	item.routeEpisode, item.routeEpisodeSlot = "EP02", 2
	item.historyRoute = true
	fresh := recoveryItem("a")
	fresh.Episodes = []string{"https://cdn.example/two", "https://cdn.example/one", "https://cdn.example/three"}
	for _, titles := range [][]string{{"第２集"}, {"第２集", ""}, {"EP02", "第２話"}} {
		fresh.EpisodeTitles = titles
		got := c.resolvePlayback(t.Context(), item, item, 1, false, false, &watchDetail{detail: fresh})
		if got.problem == "" || got.media != "" {
			t.Errorf("stale route accepted for %q: %s", titles, got.media)
		}
		other := fresh
		other.Source = "b"
		got = c.resolvePlayback(t.Context(), other, item, 1, true, false, &watchDetail{detail: other})
		if rawEpisode(&other, 1) == "" {
			if got.media != other.Episodes[0] || got.providerEpisode != 1 {
				t.Errorf("unique fallback for %q: %s / %s", titles, got.media, got.problem)
			}
		} else if got.problem == "" || got.media != "" {
			t.Error("duplicate fallback accepted")
		}
	}
}

func TestPartialEpisodeLabelsDoNotRepeat(t *testing.T) {
	item := recoveryItem("a")
	item.routeEpisode = "EP02"
	item.routeEpisodeSlot = 2
	item.Episodes = []string{"one", "two", "three"}
	item.EpisodeTitles = []string{"EP01"}
	if episodeKey(item, 1) != "2" || !strings.Contains(playbackIdentityQuery(item, 1), "episodeLabel=EP02") {
		t.Fatal("lost current episode")
	}
	if strings.Contains(playbackIdentityQuery(item, -1), "episodeLabel") {
		t.Fatal("whole-series resume inherited a single episode")
	}
	client := newAPIClient("https://site.example", "test")
	fresh := recoveryItem("a")
	fresh.Episodes = []string{"https://cdn.example/one", "https://cdn.example/two", "https://cdn.example/three"}
	fresh.EpisodeTitles = []string{"第1集", "第2集", "第3集"}
	for _, titles := range [][]string{{"EP01"}, {"EP01", "EP02", ""}} {
		item.EpisodeTitles = titles
		if strings.Contains(playbackIdentityQuery(item, 2), "EP02") || episodeKey(item, 2) != "" || sourceEpisodeIndex(item, fresh, 2) != 2 {
			t.Fatal("stale label reused for next episode", titles)
		}
		got := client.resolvePlayback(t.Context(), item, item, 2, false, false, &watchDetail{detail: fresh})
		if got.media != fresh.Episodes[2] || got.providerEpisode != 3 {
			t.Fatal(got)
		}
	}
}
