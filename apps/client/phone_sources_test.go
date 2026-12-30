package main

import (
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

const manualBatch = `data: {"type":"source_result","results":[{"source":"b","id":"1","title":"剧","year":"2026","episodes":["one","two"]},{"source":"x","id":"1","title":"剧","year":"2025","episodes":["one","two"]}]}`

func TestHistoryLineOnlySuggestsMatchingPlayedEpisode(t *testing.T) {
	h := newRecoveryHarness(t, nil)
	row := func(source, year string, episode int) libraryEntry {
		return libraryEntry{Source: source, ID: "1", playRecord: playRecord{Title: "剧", Year: year, Index: episode, PlayTime: 42}}
	}
	a := row("a", "2026", 2)
	h.client.rememberHistoryLine(a, []libraryEntry{a, row("b", "2025", 2), row("c", "2026", 1), row("d", "2026", 2)})
	h.takePreviousSource(false)
	if h.lastPlaying == nil || h.lastPlaying.Source != "d" || h.previousSource != nil || h.client.historyLine != nil {
		t.Fatal("incorrect manual history suggestion")
	}
}

func TestHistoryRecoveryChecksDetailBeforeDiscovery(t *testing.T) {
	for _, mode := range []string{"same", "changed year", "missing episode", "disabled", "manual"} {
		t.Run(mode, func(t *testing.T) {
			var details, searches atomic.Int32
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/api/search/ws" {
					searches.Add(1)
					return updateResponse(200, ""), nil
				}
				if req.URL.Query().Get("source") == "b" {
					details.Add(1)
					switch mode {
					case "changed year":
						return updateResponse(200, `{"title":"剧","year":"2025","episodes":["one","two"]}`), nil
					case "missing episode":
						return updateResponse(200, `{"title":"剧","year":"2026","episodes":["one"]}`), nil
					}
					return playable("fresh"), nil
				}
				return updateResponse(404, ""), nil
			})
			record := playRecord{Title: "剧", Year: "2026", Index: 2, PlayTime: 76}
			h.client.rememberHistoryLine(libraryEntry{Source: "a", ID: "1", playRecord: record},
				[]libraryEntry{{Source: "b", ID: "1", playRecord: record}})
			h.disableAuto = mode == "disabled"
			h.start(mode == "manual")
			h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
			switch mode {
			case "same":
				if h.view.media != "https://cdn.example/fresh" || h.position != 76 || details.Load() != 1 || searches.Load() != 0 {
					t.Fatal(h.view, details.Load(), searches.Load())
				}
			case "disabled", "manual":
				if !h.view.failed || details.Load() != 0 || searches.Load() != 0 {
					t.Fatal("unexpected automatic recovery")
				}
			default:
				if !h.view.failed || details.Load() != 1 || searches.Load() == 0 {
					t.Fatal("stale history must fall through to discovery", h.view, details.Load(), searches.Load())
				}
			}
		})
	}
}

func TestManualRechecksPreviousSourceWhenSearchFails(t *testing.T) {
	for _, mode := range []string{"same", "changed year", "missing episode"} {
		t.Run(mode, func(t *testing.T) {
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/api/search/ws" {
					return updateResponse(503, ""), nil
				}
				if req.URL.Path != "/api/detail" || req.URL.Query().Get("source") != "b" {
					t.Errorf("unexpected request %s", req.URL.Path)
				}
				switch mode {
				case "changed year":
					return updateResponse(200, `{"title":"剧","year":"2025","episodes":["one","two"]}`), nil
				case "missing episode":
					return updateResponse(200, `{"title":"剧","year":"2026","episodes":["one"]}`), nil
				}
				return playable("b"), nil
			})
			h.client.rememberSwitch(recoveryItem("b"), h.original, 1)
			h.takePreviousSource(true)
			h.previousSource = nil
			var result manualResult
			defer h.lookupManual(h.original, 1, false, func(m manualResult) { result = m })()
			h.until(t, time.Second, func() bool { return result.done })
			if result.err == nil || (len(result.rows) == 1) != (mode == "same") {
				t.Fatal(result)
			}
		})
	}
}

func TestManualChecksSparseTVBoxResults(t *testing.T) {
	var checks atomic.Int32
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case "/api/search/ws":
			resp := updateResponse(200, `data: {"type":"source_result","results":[{"source":"b","id":"1","title":"剧"},{"source":"b","id":"1","title":"剧"},{"source":"c","id":"1","title":"剧"},{"source":"d","id":"1","title":"剧"}]}`+"\n"+`data: {"type":"complete"}`)
			resp.Header.Set("Content-Type", "text/event-stream")
			return resp, nil
		case "/api/detail":
			checks.Add(1)
			switch req.URL.Query().Get("source") {
			case "b":
				return playable("b"), nil
			case "c":
				return updateResponse(200, `{"title":"剧","year":"2025","episodes":["a","b"]}`), nil
			case "d":
				return updateResponse(200, `{"title":"剧","year":"2026","episodes":["a"]}`), nil
			}
		}
		t.Errorf("unexpected request %s", req.URL.Path)
		return updateResponse(404, ""), nil
	})
	var result manualResult
	defer h.lookupManual(h.original, 1, false, func(m manualResult) { result = m })()
	h.until(t, 2*time.Second, func() bool { return result.done })
	if result.err != nil || checks.Load() != 3 || len(result.rows) != 1 || result.rows[0].Source != "b" {
		t.Fatalf("checks=%d, result=%+v", checks.Load(), result)
	}
}

func TestFailedPlaybackKeepsVerifiedIdentity(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	item := searchResult{Title: "剧", Source: "a", ID: "1"}
	d := recoveryItem("a")
	d.Episodes = []string{"/api/tvbox/play?key=wrong"}
	result := c.resolvePlayback(t.Context(), item, item, 0, false, false, &watchDetail{detail: d})
	if result.problem == "" || result.media != "" || !identifiable(result.detail) {
		t.Fatalf("%+v", result)
	}
	d.ID = "other"
	result = c.resolvePlayback(t.Context(), item, item, 0, false, false, &watchDetail{detail: d})
	if identifiable(result.detail) {
		t.Fatal("accepted unrelated identity")
	}
	if playbackFailure(fmt.Errorf("secret: %w", spiderIssue("download")), "") != spiderIssue("download").Error() {
		t.Fatal("unsafe diagnostic")
	}
}

func TestPrimaryRetryOnce(t *testing.T) {
	for _, status := range []int{503, 403, 502} {
		calls := 0
		c := newAPIClient("https://site.example", "test")
		c.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if status == 503 && calls == 2 {
				return playable("a"), nil
			}
			return updateResponse(status, `{"error":"private"}`), nil
		})}
		item := recoveryItem("a")
		got := c.resolveAndroid(t.Context(), item, item, 1, false, false)
		want := 2
		if status == 403 {
			want = 1
		}
		if calls != want || (got.media != "") != (status == 503) {
			t.Fatalf("status %d: %d calls, %s", status, calls, got.problem)
		}
	}
}

func TestManualEarlyChoiceAndBrokenStream(t *testing.T) {
	release := make(chan struct{})
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		reader, writer := io.Pipe()
		go func() {
			defer writer.Close()
			fmt.Fprintln(writer, manualBatch)
			select {
			case <-release:
				fmt.Fprintln(writer, manualBatch)
			case <-req.Context().Done():
			}
		}()
		return &http.Response{StatusCode: 200, Body: reader, Header: http.Header{"Content-Type": {"text/event-stream"}}}, nil
	})
	seed := recoveryItem("z")
	seed.Episodes = []string{"one", "two"}
	h.rows = []searchResult{seed}
	var result manualResult
	defer h.lookupManual(h.original, 1, false, func(m manualResult) { result = m })()
	if len(result.rows) != 1 || result.rows[0].Source != "z" {
		t.Fatal("missing immediate choice")
	}
	h.until(t, time.Second, func() bool { return len(result.rows) >= 2 })
	if result.done || result.rows[0].Source != "z" || result.rows[1].Source != "b" {
		t.Fatal("unstable first batch")
	}
	close(release)
	h.until(t, time.Second, func() bool { return result.done })
	if result.err == nil || len(result.rows) != 2 || result.status() == "" || len(h.client.lastManual.rows) != 0 {
		t.Fatal("partial results lost, duplicated or cached")
	}
}

func TestManualReuseAndRefresh(t *testing.T) {
	var calls atomic.Int32
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if calls.Add(1) == 2 && req.URL.Query().Get("refresh") != "1" {
			t.Error("refresh skipped")
		}
		resp := updateResponse(200, manualBatch+"\n"+`data: {"type":"complete"}`)
		resp.Header.Set("Content-Type", "text/event-stream")
		return resp, nil
	})
	run := func(index int, refresh bool) int {
		h.rows = nil
		var result manualResult
		defer h.lookupManual(h.original, index, refresh, func(m manualResult) { result = m })()
		h.until(t, time.Second, func() bool { return result.done })
		if result.err != nil {
			t.Fatal(result.err)
		}
		return len(result.rows)
	}
	if run(0, false) != 1 || run(1, false) != 1 || calls.Load() != 1 {
		t.Fatal("episode did not reuse search")
	}
	if run(1, true) != 1 || calls.Load() != 2 {
		t.Fatal("explicit refresh did not search")
	}
	if run(2, false) != 0 || calls.Load() != 3 {
		t.Fatal("missing episode treated as available")
	}
}

func TestManualVerifiedPriorAndRefresh(t *testing.T) {
	var calls atomic.Int32
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.URL.Path != "/api/search/ws" || req.URL.Query().Get("refresh") != "1" {
			t.Errorf("unexpected %s", req.URL)
		}
		resp := updateResponse(200, manualBatch+"\n"+`data: {"type":"complete"}`)
		resp.Header.Set("Content-Type", "text/event-stream")
		return resp, nil
	})
	old := recoveryItem("z")
	old.Episodes = []string{"one", "two"}
	h.rows = []searchResult{old}
	h.client.lastManual = manualSnapshot{h.original.Source, h.original.ID, time.Now(), h.rows}
	prior := recoveryItem("z")
	h.lastPlaying = &prior
	run := func(refresh bool, want string) {
		t.Helper()
		var result manualResult
		defer h.lookupManual(h.original, 1, refresh, func(m manualResult) { result = m })()
		h.until(t, time.Second, func() bool { return result.done })
		if result.err != nil || len(result.rows) != 1 || result.rows[0].Source != want {
			t.Fatal(result)
		}
	}
	run(false, "z")
	if calls.Load() != 0 {
		t.Fatal("verified previous line triggered search")
	}
	h.lastPlaying = nil
	run(true, "b")
	run(false, "b")
	if calls.Load() != 1 {
		t.Fatal("unexpected request count", calls.Load())
	}
}

func TestManualCancelQueuedResults(t *testing.T) {
	h := newRecoveryHarness(t, func(*http.Request) (*http.Response, error) {
		resp := updateResponse(200, manualBatch+"\n"+`data: {"type":"complete"}`)
		resp.Header.Set("Content-Type", "text/event-stream")
		return resp, nil
	})
	n := 0
	cancel := h.lookupManual(h.original, 1, false, func(manualResult) { n++ })
	select {
	case fn := <-h.updates:
		cancel()
		fn()
	case <-time.After(time.Second):
		t.Fatal("no batch")
	}
	select {
	case fn := <-h.updates:
		fn()
	case <-time.After(time.Second):
		t.Fatal("no completion")
	}
	if n != 1 || len(h.rows) != 0 || len(h.client.lastManual.rows) != 0 {
		t.Fatal("cancelled update applied")
	}
}
