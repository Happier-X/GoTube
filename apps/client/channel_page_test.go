package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestChannelParallelCacheAndPagination(t *testing.T) {
	var hits atomic.Int32
	both := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-r.Context().Done():
			return
		}
		kind := r.URL.Query().Get("kind")
		if r.URL.Query().Get("start") != "0" && kind == "movie" {
			http.Error(w, "offline", 503)
			return
		}
		fmt.Fprintf(w, `{"list":[{"id":"%s","title":"同名"},{"id":"shared","title":"重复"}]}`, kind)
	})
	client := newAPIClient("https://test.example", "")
	client.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w.Result(), nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for _, start := range []int{0, 0, 25, 25} {
		items, more, err := new(channelBatch).fetch(ctx, client, channelRequest("anime", "全部", "全部", "全部", "U", start), nil)
		if (err != nil) != (start == 25) || more || len(items) < 2 || items[0].ID != "tv" {
			t.Fatal(items, more, err)
		}
		if start == 0 && (len(items) != 3 || items[1].ID != "movie" || items[2].ID != "shared") {
			t.Fatal(items)
		}
		if start == 25 && len(items) != 2 {
			t.Fatal(items)
		}
	}
	if hits.Load() != 6 {
		t.Fatal(hits.Load())
	}
}

func TestChannelPreviewAndRetry(t *testing.T) {
	var tv, movie atomic.Int32
	gate := make(chan struct{})
	client := newAPIClient("https://test.example", "")
	client.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		kind := r.URL.Query().Get("kind")
		if kind == "tv" {
			tv.Add(1)
		} else if movie.Add(1) == 1 {
			select {
			case <-gate:
				return nil, context.DeadlineExceeded
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		}
		return updateResponse(200, fmt.Sprintf(`{"list":[{"id":"%s"}]}`, kind)), nil
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var batch channelBatch
	queries := channelRequest("anime", "全部", "全部", "全部", "U", 25)
	items, _, err := batch.fetch(ctx, client, queries, func(partial []recommendation) {
		if len(partial) != 1 || partial[0].ID != "tv" {
			t.Fatal(partial)
		}
		close(gate)
	})
	if ctx.Err() != nil || err == nil || len(items) != 1 || items[0].ID != "tv" {
		t.Fatal(items, err, ctx.Err())
	}
	items, _, err = batch.fetch(ctx, client, queries, nil)
	if err != nil || len(items) != 2 || items[0].ID != "tv" || items[1].ID != "movie" || tv.Load() != 1 || movie.Load() != 2 {
		t.Fatal(items, err, tv.Load(), movie.Load())
	}
}
