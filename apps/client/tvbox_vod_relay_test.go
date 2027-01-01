package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func fixtureVODRelay(t *testing.T, name string, data []byte) (string, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	const ref = "https://site.example/"
	client := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.Header.Get("Referer") != ref || r.Header.Get("Authorization") != "" {
			t.Error("unexpected upstream headers")
		}
		w := httptest.NewRecorder()
		w.Header().Set("ETag", `"file1"`)
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
		resp := w.Result()
		resp.Request = r
		return resp, nil
	})}
	root, err := openVODRelay(t.Context(), client, "https://cdn.example/"+name+"?sig=secret", map[string]string{"Referer": ref}, false)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 0 {
		t.Fatal("relay registration performed network I/O")
	}
	return root, &calls
}

func TestVODRelayReplay(t *testing.T) {
	if !flvVOD("https://cdn.example/file.FLV?sig=x") || flvVOD("https://cdn.example/file.mp4?sig=.flv") {
		t.Fatal("incorrect FLV URL classification")
	}
	data := bytes.Repeat([]byte("0123456789abcdef"), 65536)
	for range 2 {
		root, calls := fixtureVODRelay(t, "movie.mp4", data)
		for _, span := range []string{"bytes=0-524287", "bytes=123-456"} {
			req, err := http.NewRequestWithContext(t.Context(), "GET", root, nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Range", span)
			resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
			if err != nil {
				t.Fatal(err)
			}
			b, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || resp.StatusCode != 206 {
				t.Fatalf("%s: %v %v", span, resp.Status, err)
			}
			if span == "bytes=123-456" && (!bytes.Equal(b, data[123:457]) || resp.Header.Get("Content-Range") != "bytes 123-456/1048576") {
				t.Fatal("incorrect cached range")
			}
			if calls.Load() != 1 {
				t.Fatalf("%s upstream calls %d", span, calls.Load())
			}
		}
	}
}
