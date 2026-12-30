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

func TestTVBoxEpisodeMediaIsolation(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	const route = "/api/tvbox/play?key=tvbox%3Atest&sourceId=7&episodeIndex="
	const cdn = "https://cdn.example/"
	proxy := func(id string) string {
		return "/api/proxy-m3u8?" + url.Values{"url": {cdn + id + ".m3u8"}, "token": {"ticket-" + id}}.Encode()
	}
	calls := 0
	c.http.Transport = updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		id := req.URL.Query().Get("episodeIndex")
		resp := map[string]any{"url": cdn + id + ".m3u8"}
		if id != "2" {
			resp["playbackUrl"] = proxy(id)
			resp["qualities"] = []streamQuality{{Name: "高清", URL: cdn + id + "-hd.m3u8"}}
		}
		body, _ := json.Marshal(resp)
		return updateResponse(200, string(body)), nil
	})
	original := searchResult{Source: "test", ID: "7", Episodes: []string{route + "0", route + "1", route + "2", cdn + "3.mp4"},
		PlaybackURLs: []string{"", "", proxy("expired"), proxy("3")}}
	d := original
	resolve := func(index int) {
		t.Helper()
		if err := c.resolveTVBoxEpisode(t.Context(), &d, index); err != nil {
			t.Fatal(err)
		}
	}
	resolve(0)
	if len(d.qualities[1]) != 0 || len(d.qualities[3]) != 0 {
		t.Error("unresolved or direct episode inherited another episode's qualities")
	}
	playing := d
	resolve(1)
	resolve(2)
	resolve(0)
	if calls != 3 {
		t.Errorf("unexpected repeat resolution: %d", calls)
	}
	for index, id := range []string{"0", "1"} {
		q := d.qualities[index]
		if len(q) != 1 || q[0].URL != cdn+id+"-hd.m3u8" {
			t.Errorf("episode %d quality leaked: %v", index, q)
		}
		if c.vodURL(&d, index) != c.base+proxy(id) {
			t.Errorf("lost proxy for episode %d", index)
		}
	}
	if len(d.qualities[2]) != 0 || c.vodURL(&d, 2) != cdn+"2.m3u8" || c.vodURL(&d, 3) != c.base+proxy("3") {
		t.Error("direct resolution kept a stale ticket or discarded a sibling")
	}
	if original.Episodes[0] != route+"0" || original.PlaybackURLs[0] != "" || playing.Episodes[1] != route+"1" ||
		playing.PlaybackURLs[1] != "" || len(playing.qualities[1]) != 0 {
		t.Error("resolving a copy changed the active or cached episode list")
	}
	// A refresh may return a direct file and no qualities for the same slot.
	prior := d
	d.setEpisodeMedia(0, route+"0")
	c.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
		return updateResponse(200, `{"url":"https://cdn.example/replacement.mp4"}`), nil
	})
	resolve(0)
	if len(d.qualities[0]) != 0 || c.vodURL(&d, 0) != cdn+"replacement.mp4" ||
		len(d.qualities[1]) != 1 || c.vodURL(&d, 1) != c.base+proxy("1") ||
		len(prior.qualities[0]) != 1 || c.vodURL(&prior, 0) != c.base+proxy("0") {
		t.Fatal("refresh did not isolate replacement, sibling and previous snapshot")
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

func TestPlaybackAdBlockExtensionlessQuality(t *testing.T) {
	saved := mediaRelayWrap
	defer func() { mediaRelayWrap = saved }()
	c := newAPIClient("https://site.example", "")
	c.playbackSettings = &deviceStore{dir: t.TempDir()}
	base, _ := url.Parse("https://cdn.example.com/index.m3u8")
	variants, _ := phoneVariants(base, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2000000\nquality?id=2&token=a%2Bb")
	if len(variants) != 1 {
		t.Fatal(variants)
	}
	const raw = "https://cdn.example.com/quality?id=2&token=a%2Bb"
	const local = "http://127.0.0.1:44500/m/advariant.m3u8"
	calls := 0
	mediaRelayWrap = func(ctx context.Context, u string, headers map[string]string, filter bool) (string, error) {
		calls++
		if u != raw || !filter {
			t.Fatal(u, filter)
		}
		return local, nil
	}
	if v, e := c.preparePlayableMedia(t.Context(), raw, nil); v != raw || e != nil || calls != 0 {
		t.Fatal(v, e, calls)
	}
	if v, e := c.prepareMedia(t.Context(), variants[0].URL, nil, true); v != local || e != nil || calls != 1 || relayMaster(v) != raw {
		t.Fatal(v, e, calls)
	}
}

func TestRelayQualityPreservesLocalPlaylist(t *testing.T) {
	saved := mediaRelayWrap
	t.Cleanup(func() { mediaRelayWrap = saved })
	const master = "http://127.0.0.1:44500/m/quality-test.m3u8"
	const child = master + "?u=http%3A%2F%2Fcdn.example%2Fquality%3Fid%3D2&tag=signed&playlist=1"
	mediaRelayWrap = func(context.Context, string, map[string]string, bool) (string, error) {
		return master, nil
	}
	c := newAPIClient("https://site.example", "")
	if got, err := c.preparePlayableMedia(t.Context(), "http://cdn.example/master.m3u8", nil); got != master || err != nil {
		t.Fatal(got, err)
	}
	const variant = "\n#EXT-X-STREAM-INF:BANDWIDTH=1200000,RESOLUTION=1280x720\n"
	bad := []string{
		strings.Replace(child, "44500", "44501", 1),
		strings.Replace(child, "quality-test", "other", 1),
		strings.Replace(child, "&playlist=1", "", 1),
		strings.Replace(child, "&playlist=1", "&sync=1&playlist=1", 1),
	}
	text := "#EXTM3U" + variant + strings.Join(bad, variant) + variant + child
	fetch := func(context.Context, string) (*http.Response, error) {
		return updateResponse(http.StatusOK, text), nil
	}
	items, _, err := readVariants(t.Context(), fetch, master)
	if err != nil || len(items) != 1 || items[0].URL != child || mediaURLProblem(child, c.base) != "" {
		t.Fatalf("relay quality lost: %v %v", items, err)
	}
	for _, raw := range append(bad, child+"&extra=1") {
		if registeredRelay(raw) {
			t.Fatalf("unrelated relay URL registered: %s", raw)
		}
	}
	if items, _, _ := readVariants(t.Context(), fetch, "https://cdn.example/master.m3u8"); len(items) != 0 {
		t.Fatal("external master must not select local URLs")
	}
}

func TestPlaybackAdBlockLocalHLS(t *testing.T) {
	saved := mediaRelayWrap
	defer func() { mediaRelayWrap = saved }()
	const raw = "https://cdn.example.com/show/index.m3u8?auth=a%2Bb"
	const local = "http://127.0.0.1:44500/m/adcheck.m3u8"
	store := &deviceStore{dir: t.TempDir()}
	c := newAPIClient("https://site.example", "session")
	c.playbackSettings = store
	d := searchResult{Source: "demo", ID: "1", Episodes: []string{raw}}
	calls := 0
	mediaRelayWrap = func(ctx context.Context, url string, headers map[string]string, filter bool) (string, error) {
		calls++
		if url != raw || filter != (calls == 1) || (calls == 2 && headers["Referer"] != "https://origin.example/") {
			t.Fatal(url, headers, filter)
		}
		return local, nil
	}
	resolve := func() androidResolved {
		return c.resolvePlayback(t.Context(), d, d, 0, false, false, &watchDetail{detail: d})
	}
	if r := resolve(); r.media != local || r.problem != "" || r.detail.Episodes[0] != raw || androidMediaKey(r.media) != raw || calls != 1 {
		t.Fatalf("local filtering: %+v (%d)", r, calls)
	}
	if err := store.saveSettings(settings{DisablePlaybackAdBlock: true}); err != nil {
		t.Fatal(err)
	}
	if r := resolve(); r.media != raw || calls != 1 {
		t.Fatal(r, calls)
	}
	if v, e := c.preparePlayableMedia(t.Context(), raw, map[string]string{"Referer": "https://origin.example/"}); v != local || e != nil || calls != 2 {
		t.Fatal(v, e, calls)
	}
}

func TestPlaybackAdBlockRetrySameEpisodeOnce(t *testing.T) {
	h := newRecoveryHarness(t, nil)
	h.tried = map[string]bool{}
	h.client.playbackSettings = &deviceStore{dir: t.TempDir()}
	saved := mediaRelayWrap
	defer func() { mediaRelayWrap = saved }()
	const original = "https://cdn.example.com/episode2.m3u8?key=abc%2B123"
	mediaRelayWrap = func(_ context.Context, u string, headers map[string]string, enabled bool) (string, error) {
		if !enabled || u != original {
			t.Fatal(u, enabled)
		}
		if len(headers) > 0 {
			return "http://127.0.0.1:44500/m/required-headers.m3u8", nil
		}
		return "http://127.0.0.1:44500/m/filtered-start.m3u8", nil
	}
	wrap := func(headers map[string]string) string {
		v, err := h.client.preparePlayableMedia(t.Context(), original, headers)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	d := h.original
	d.Episodes = []string{"", original}
	first := androidPlayAttempt{detail: &d, media: wrap(nil), generation: h.begin(d)}
	required := first
	required.media = wrap(map[string]string{"Referer": "https://origin.example/"})
	if h.retryFilteredStart(required, false) || h.retryFilteredStart(first, true) {
		t.Fatal("must not drop required headers or change an active timeline")
	}
	d.ProxyMode = true
	if h.retryFilteredStart(first, false) {
		t.Fatal("must not bypass site proxy")
	}
	d.ProxyMode = false
	if !h.retryFilteredStart(first, false) || h.view.media != original || h.view.detail != &d || h.position != 76 || h.index != 1 || h.alternates != 0 {
		t.Fatalf("lost original episode or progress: %+v", h.view)
	}
	if h.retryFilteredStart(first, false) || h.retryFilteredStart(h.view, false) {
		t.Fatal("stale or direct failure retried")
	}
}
