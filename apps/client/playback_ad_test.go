package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestPlaybackAdBlockUsesSiteMediaURL(t *testing.T) {
	const site, source = "https://site.example", "demo+源"
	const original = "https://cdn.example/video.m3u8?auth=a%2Bb"
	const publicToken = "public+token/令牌"
	proxy := "/api/proxy-m3u8?" + url.Values{
		"url": {original}, "source": {source}, "token": {publicToken}, "proxySegments": {"true"},
	}.Encode()
	store := &deviceStore{dir: t.TempDir()}
	client := newAPIClient(site, "login-session")
	client.playbackSettings = store
	calls := 0
	client.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		want := "true"
		if calls == 2 {
			want = "false"
		}
		if req.URL.Path != "/api/source-detail" || req.URL.Query().Get("adblock") != want ||
			req.URL.Query().Get("episodeIndex") != "0" ||
			req.URL.Query().Get("source") != source || req.Header.Get("Authorization") != "Bearer login-session" {
			t.Fatalf("unexpected playback detail request (%s, adblock=%q)", req.URL.Path, req.URL.Query().Get("adblock"))
		}
		media := proxy
		if calls == 2 {
			media += "&adblock=false"
		}
		body, err := json.Marshal(searchResult{
			ID: "1", Source: source, ProxyMode: true, Episodes: []string{original}, PlaybackURLs: []string{media},
		})
		if err != nil {
			t.Fatal(err)
		}
		return updateResponse(200, string(body)), nil
	})}

	item := searchResult{ID: "1", Source: source}
	result := client.resolveAndroid(context.Background(), item, item, 0, false, false)
	if result.media != site+proxy || result.problem != "" || result.direct != "" ||
		result.detail.Episodes[0] != original || strings.Contains(result.media, "login-session") ||
		!supportedPreload(result.media, site) {
		t.Fatalf("unexpected route for proxied playback: %+v", result)
	}
	if err := store.saveSettings(settings{DisablePlaybackAdBlock: true}); err != nil {
		t.Fatal(err)
	}
	result = client.resolveAndroid(context.Background(), item, item, 0, false, false)
	if result.media != site+proxy+"&adblock=false" || result.problem != "" || result.direct != "" {
		t.Fatalf("switch did not disable filtering while keeping the proxy: %+v", result)
	}
}

func TestSelectedEpisodeProxyRequest(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		c := newAPIClient("https://site.example", "session")
		c.playbackSettings = &deviceStore{dir: t.TempDir()}
		if enabled {
			c.direct = newDirectCatalog()
		}
		c.http.Transport = updateRoundTrip(func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/search/plan" {
				return updateResponse(200, directFixture), nil
			}
			if req.URL.Path != "/api/source-detail" {
				t.Error(req.URL.Path)
			}
			switch req.URL.Query().Get("id") {
			case "series":
				if req.URL.Query().Get("episodeIndex") != "1" {
					t.Error("missing selected index")
				}
				return updateResponse(200, `{"episodes":["https://cdn.example/1.m3u8","https://cdn.example/2.m3u8"],"playbackUrls":["","/api/proxy-m3u8?url=https%3A%2F%2Fcdn.example%2F2.m3u8"]}`), nil
			default:
				if req.URL.Query().Has("episodeIndex") {
					t.Error("unexpected index for full detail")
				}
				return updateResponse(200, `{"episodes":["https://cdn.example/1.m3u8"]}`), nil
			}
		})
		d, err := c.episodeDetails(t.Context(), searchResult{Source: "remote", ID: "series"}, 1)
		if err != nil || len(d.Episodes) != 2 || !strings.HasPrefix(c.vodURL(&d, 1), c.base+"/api/proxy-m3u8?") {
			t.Fatal(err, d)
		}
		if _, err := c.detail(t.Context(), "remote", "all", true); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTVBoxPlaybackAdBlockKeepsResolvedOriginal(t *testing.T) {
	const original = "https://cdn.example/index.m3u8"
	path := "/api/proxy-m3u8?" + url.Values{"url": {original}, "source": {"tb_t4_0123456789abcdefabcd"}}.Encode()
	client := newAPIClient("https://site.example/base", "login-session")
	client.playbackSettings = &deviceStore{dir: t.TempDir()}
	client.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/base/api/tvbox/play" || req.URL.Query().Get("adblock") != "true" {
			t.Fatalf("unexpected TVBox request: %s", req.URL.Path)
		}
		out, err := json.Marshal(map[string]string{"url": original, "playbackUrl": path})
		if err != nil {
			t.Fatal(err)
		}
		return updateResponse(200, string(out)), nil
	})}
	detail := searchResult{Source: "tb_t4_0123456789abcdefabcd", ID: "1", Episodes: []string{"/api/tvbox/play?key=tvbox%3Atb_t4_0123456789abcdefabcd&sourceId=1&episodeIndex=0"}}
	if err := client.resolveTVBoxEpisode(context.Background(), &detail, 0); err != nil {
		t.Fatal(err)
	}
	if detail.Episodes[0] != original || client.vodURL(&detail, 0) != client.base+path {
		t.Fatalf("unexpected TVBox result: %+v", detail)
	}
}

func TestPlaybackAdBlockRejectsInvalidMediaAlternatives(t *testing.T) {
	const original = "https://cdn.example/play.m3u8"
	client := newAPIClient("https://site.example", "login-session")
	for _, media := range []string{
		"",
		"https://other.example/api/proxy-m3u8?url=" + original,
		"//other.example/api/proxy-m3u8?url=" + original,
		"/api/proxy/vod/m3u8?url=" + original,
		"/api/proxy-m3u8?url=https://user:password@cdn.example/index.m3u8",
		"/api/proxy-m3u8?url=file:///index.m3u8",
		"/api/proxy-m3u8?url=",
	} {
		detail := searchResult{Episodes: []string{original}, PlaybackURLs: []string{media}}
		if got := client.vodURL(&detail, 0); got != original {
			t.Errorf("%q replaced the original with %q", media, got)
		}
	}

	for _, detail := range []searchResult{
		{live: true, Episodes: []string{original}},
		{Source: "directplay", Episodes: []string{original}},
	} {
		detail.PlaybackURLs = []string{"/api/proxy-m3u8?url=" + original}
		if got := client.vodURL(&detail, 0); got != original {
			t.Errorf("unexpected change to live or direct playback: %q", got)
		}
	}
}
