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
		post: func(fn func()) { h.updates <- fn }, show: func(v androidPlayAttempt) { h.view = v }, notify: func(string) {},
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
		h.warm()
		h.failed(*h.view.detail, "error")
		h.until(t, time.Second, func() bool { return h.view.detail != nil })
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
