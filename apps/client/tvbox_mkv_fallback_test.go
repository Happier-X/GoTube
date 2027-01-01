package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
)

func TestMKVOriginalSourceBoundary(t *testing.T) {
	if !mkvCandidate("https://cdn.example/Movie.MKV?sig=123") {
		t.Fatal("signed HTTPS MKV missed")
	}
	for _, raw := range []string{
		"/storage/emulated/0/movie.mkv", "file:///data/user/0/movie.mkv", "content://library/movie.mkv",
		"C:/Movies/movie.mkv", "http://cdn.example/movie.mkv", "https://127.0.0.1/movie.mkv",
		"https://user@cdn.example/movie.mkv", "https://cdn.example/movie.mp4?name=movie.mkv",
	} {
		if mkvCandidate(raw) {
			t.Errorf("unexpected network probe for %q", raw)
		}
	}
}

func TestMKVOriginalRelayAfterProbe(t *testing.T) {
	const source = "https://cdn.example/movie.mkv?sig=123"
	const referer = "https://watch.example/"
	const data = "invalid MKV for direct playback fallback"
	client := playbackHTTP("", true, false)
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != source || r.Header.Get("Referer") != referer || r.Header.Get("Authorization") != "" || r.Header.Get("Range") == "" {
			t.Errorf("unexpected upstream request %s %v", r.URL, r.Header)
		}
		w := httptest.NewRecorder()
		http.ServeContent(w, r, "movie.mkv", time.Time{}, strings.NewReader(data))
		return w.Result(), nil
	})
	raw, err := openPlaybackRelay(t.Context(), client, source, map[string]string{
		"Referer": referer, "Authorization": "filtered",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(raw, "http://127.0.0.1:") || strings.Contains(raw, "sig=") {
		t.Fatal("unexpected relay URL", raw)
	}
	local := localVideoClient()
	defer local.CloseIdleConnections()
	probe, cancel := context.WithCancel(t.Context())
	_, err = media.Open(probe, local, raw, 0)
	cancel()
	if err == nil || !strings.Contains(err.Error(), "not an EBML") {
		t.Fatalf("probe failed before parsing: %v", err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", "bytes=8-10")
	resp, err := local.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 206 || string(body) != "MKV" {
		t.Fatalf("original seek: %d %q %v", resp.StatusCode, body, err)
	}
}

func TestMKVOriginalResume(t *testing.T) {
	at := mkvResume(45, videoState{})
	if at != 45 {
		t.Fatal("probe lost starting progress", at)
	}
	at = mkvResume(at, videoState{Ready: true, DurationMS: 120000, PositionMS: 73600})
	for _, v := range []videoState{{}, {Ready: true}, {Ready: true, DurationMS: 120000, Ended: true}} {
		at = mkvResume(at, v)
		if at != 73 {
			t.Fatal("remount lost progress", at)
		}
	}
}
