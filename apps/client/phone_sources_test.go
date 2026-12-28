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
