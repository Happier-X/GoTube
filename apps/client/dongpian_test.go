package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Exercise the handoff from an opaque episode/quality selection through
// MyDouyin Web and the native player's real loopback playlist relay.
func TestDPNativePlayback(t *testing.T) {
	const origin = "https://media.example.org"
	c, err := newDPClient(origin, "")
	if err != nil {
		t.Fatal(err)
	}
	c.cookie = "mydouyin_web=test"
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		switch r.URL.Path {
		case "/api/v1/modes/dongpian/detail":
			io.WriteString(w, `{"card":{"id":"film","title":"心诉"},"routes":[{"id":"auto","name":"智能优选","episodes":[{"index":3,"id":"ep|4","title":"第4集"}]}]}`)
		case "/api/v1/play":
			var selection struct {
				EpisodeIndex                int
				EpisodeID, RouteID, Quality string
			}
			if json.NewDecoder(r.Body).Decode(&selection) != nil || selection.EpisodeIndex != 3 || selection.EpisodeID != "ep|4" || selection.RouteID != "auto" || selection.Quality != "q34" {
				t.Fatal(selection)
			}
			io.WriteString(w, `{"sessionId":"session34","streamUrl":"/media/s/id/stream.m3u8","qualities":[{"id":"q34","label":"1080zyk","active":true}]}`)
		default:
			t.Fatalf("unexpected path %s", r.URL.Path)
		}
		return w.Result(), nil
	})
	d, err := c.detail(t.Context(), "film")
	if err != nil {
		t.Fatal(err)
	}
	v, stream, err := c.video(t.Context(), d, 0, 0, "q34", "https://site.example.org")
	if err != nil {
		t.Fatal(err)
	}
	if stream.Selected != "q34" || v.title != "心诉 第4集" || len(v.headers) > 0 || vodPlaybackRelay(v, v.media, settings{}) != v.media {
		t.Fatal("player handoff")
	}
	scope := *v.dpScope
	scope.base = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Header.Get("Cookie") != c.cookie || r.Header.Get("Authorization") != "" {
			t.Error("incorrect media auth scope")
		}
		switch r.URL.Path {
		case "/media/s/id/stream.m3u8":
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, "#EXTM3U\n#EXT-X-TARGETDURATION:6\n#EXTINF:6,\n/media/s/id/seg.ts?v=a%2Fb\n#EXT-X-ENDLIST\n")
		case "/media/s/id/seg.ts":
			if r.URL.RawQuery != "v=a%2Fb" {
				t.Error("lost query")
			}
			io.WriteString(w, "segment")
		default:
			t.Error("unexpected media request")
		}
		return w.Result(), nil
	})
	for _, raw := range []string{"https://other.example.org/media/seg", origin + "/api/v1/me", origin + "/media/%2e%2e/login", "http://media.example.org/media/s"} {
		r, _ := http.NewRequest("GET", raw, nil)
		if _, err := scope.RoundTrip(r); err == nil {
			t.Fatal(raw)
		}
	}
	local, err := openVODRelay(t.Context(), &http.Client{Transport: scope}, v.media, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	get := func(raw string) string {
		r, err := http.Get(raw)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil || r.StatusCode != 200 {
			t.Fatal(r.StatusCode, err)
		}
		return string(b)
	}
	manifest := get(local)
	for _, s := range strings.Split(manifest, "\n") {
		if s == "" || strings.HasPrefix(s, "#") {
			continue
		}
		r, err := http.NewRequest("GET", local, nil)
		if err != nil {
			t.Fatal(err)
		}
		segment, err := r.URL.Parse(s)
		if err != nil || segment.Host != r.URL.Host || get(segment.String()) != "segment" {
			t.Fatal("segment not relayed")
		}
		return
	}
	t.Fatal("missing segment")
}
