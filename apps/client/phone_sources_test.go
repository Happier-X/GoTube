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
