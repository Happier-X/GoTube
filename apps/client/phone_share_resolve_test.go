package main

import (
	"context"
	"strings"
	"testing"
)

func TestResolveSharePageExtractsRelativeM3U8(t *testing.T) {
	origFetch, origWrap := sharePageFetch, mediaRelayWrap
	defer func() { sharePageFetch, mediaRelayWrap = origFetch, origWrap }()
	sharePageFetch = func(ctx context.Context, raw string) (string, string, error) {
		return `<html><script>const url = "/20230319/31557_6dd72f0f/index.m3u8?sign=abc123";</script></html>`, "https://vip.example.com/share/xyz", nil
	}
	var gotURL string
	var gotHeaders map[string]string
	mediaRelayWrap = func(ctx context.Context, raw string, headers map[string]string) (string, error) {
		gotURL, gotHeaders = raw, headers
		return "http://127.0.0.1:12345/m/test", nil
	}
	c := &apiClient{}
	d := searchResult{Episodes: []string{"https://vip.example.com/share/xyz"}}
	if err := c.resolveTVBoxEpisode(context.Background(), &d, 0); err != nil {
		t.Fatal(err)
	}
	if d.Episodes[0] != "http://127.0.0.1:12345/m/test" {
		t.Fatal(d.Episodes)
	}
	if gotURL != "https://vip.example.com/20230319/31557_6dd72f0f/index.m3u8?sign=abc123" || !strings.Contains(gotHeaders["Referer"], "/share/xyz") {
		t.Fatal(gotURL, gotHeaders)
	}
}

func TestResolveSharePageLeavesDirectM3U8Alone(t *testing.T) {
	called := false
	origFetch := sharePageFetch
	defer func() { sharePageFetch = origFetch }()
	sharePageFetch = func(ctx context.Context, raw string) (string, string, error) { called = true; return "", "", nil }
	c := &apiClient{}
	d := searchResult{Episodes: []string{"https://cdn.example.com/a/index.m3u8"}}
	if err := c.resolveTVBoxEpisode(context.Background(), &d, 0); err != nil || called {
		t.Fatal(err, called)
	}
}

func TestRelayPlaybackBoundary(t *testing.T) {
	orig := mediaRelayWrap
	defer func() { mediaRelayWrap = orig }()
	const local = "http://127.0.0.1:45231/m/example.m3u8"
	const site = "https://site.example"
	mediaRelayWrap = func(context.Context, string, map[string]string) (string, error) { return local, nil }
	c := &apiClient{base: site}
	got, err := c.preparePlayableMedia(context.Background(), "http://cdn.example/video.m3u8", nil)
	if err != nil || got != local || mediaURLProblem(got, site) != "" {
		t.Fatal(got, err, mediaURLProblem(got, site))
	}
	for _, bad := range []string{got + "?u=other", got + "x", "http://localhost:45231/m/example.m3u8", "http://cdn.example/video.m3u8"} {
		if mediaURLProblem(bad, site) == "" {
			t.Fatal("accepted", bad)
		}
	}
}

func TestShareRejectsLocalTargets(t *testing.T) {
	orig := sharePageFetch
	defer func() { sharePageFetch = orig }()
	sharePageFetch = func(context.Context, string) (string, string, error) {
		return "<script>const vid = 'http://127.0.0.1/v.m3u8'</script>", "https://cdn.example/play/1", nil
	}
	if _, _, err := resolveShareMediaURL(context.Background(), "https://cdn.example/play/1"); err == nil {
		t.Fatal("accepted private media")
	}
}
