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
		items, more, err := client.channelPage(ctx, channelRequest("anime", "全部", "全部", "全部", "U", start))
		if err != nil || more || len(items) < 2 || items[0].ID != "tv" {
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
