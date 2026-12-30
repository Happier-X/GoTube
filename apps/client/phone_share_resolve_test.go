package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestTVBoxDirectFileFormats(t *testing.T) {
	original := sharePageFetch
	defer func() { sharePageFetch = original }()
	var html string
	const page = "https://cdn.example/share/episode"
	sharePageFetch = func(_ context.Context, raw string) (string, string, error) {
		if raw != page {
			t.Errorf("fetched media as HTML: %s", raw)
			return "", "", errCMS
		}
		return html, page, nil
	}
	for _, ext := range []string{".mp4", ".M4V", ".mov", ".mkv", ".WebM", "%2Ewebm"} {
		path := "/play/episode" + ext + "?sig=x%2By"
		raw := "https://cdn.example" + path
		reply := playbackReply{urls: []string{raw}}
		if choices := reply.directChoices(nil, false); len(choices) != 1 || choices[0].url != raw {
			t.Errorf("missing direct plugin file: %s", raw)
		}
		d := searchResult{Episodes: []string{raw}}
		if err := (&apiClient{}).resolveTVBoxEpisode(t.Context(), &d, 0); err != nil || d.Episodes[0] != raw {
			t.Errorf("direct link changed: %s, %v", raw, err)
		}
		html = `<script>const url = "` + path + `";</script>`
		got, headers, err := resolveShareMediaURL(t.Context(), page)
		if err != nil || got != raw || headers["Referer"] != page {
			t.Errorf("embedded file %s: %q %v %v", ext, got, headers, err)
		}
	}
	for _, raw := range []string{"https://cdn.example/play/a.mp4.html", "https://cdn.example/share/a.webm.png", "https://cdn.example/play/page?name=file.mov"} {
		u, _ := url.Parse(raw)
		if directVideoLike(raw) || looksMediaURL(raw) || !sharePagePath(u) {
			t.Errorf("page treated as media: %s", raw)
		}
	}
}

func TestTVBoxDriveQualityFormats(t *testing.T) {
	for _, ext := range []string{"m4v", "mov", "webm"} {
		raw := "https://cdn.example/media." + ext + "?sig=a%2Bb"
		c := newAPIClient("https://site.example", "tok")
		c.http = &http.Client{Transport: updateRoundTrip(func(*http.Request) (*http.Response, error) {
			return updateResponse(200, `{"url":"https://pan.quark.cn/s/demo","qualities":[{"name":"bad","url":"https://127.0.0.1/bad.mov"},{"name":"HD","url":"`+raw+`"}]}`), nil
		})}
		d := searchResult{Source: "test", ID: "1", Episodes: []string{"/api/tvbox/play?key=tvbox%3Atest&sourceId=1&episodeIndex=0"}}
		if err := c.resolveTVBoxEpisode(t.Context(), &d, 0); err != nil || d.Episodes[0] != raw {
			t.Errorf("%s fallback: %s %v", ext, d.Episodes[0], err)
		}
		if q := d.qualities[0]; len(q) != 1 || q[0].URL != raw {
			t.Errorf("rejected drive candidate in quality picker: %v", q)
		}
	}
}

func TestTVBoxFileShareBoundaries(t *testing.T) {
	original := sharePageFetch
	defer func() { sharePageFetch = original }()
	sharePageFetch = func(context.Context, string) (string, string, error) {
		t.Fatal("unexpected page fetch")
		return "", "", errCMS
	}
	c := newAPIClient("https://site.example", "tok")
	for _, raw := range []string{"https://127.0.0.1/share/a.webm", "https://10.0.0.1/play/b.mov", "https://user@cdn.example/play/a.m4v"} {
		d := recoveryItem("a")
		d.Episodes = []string{raw}
		if got := c.resolvePlayback(t.Context(), d, d, 0, false, false, &watchDetail{detail: d}); got.problem == "" {
			t.Errorf("invalid share path accepted: %s", raw)
		}
		if choices := (playbackReply{urls: []string{raw}}).directChoices(nil, false); len(choices) != 0 {
			t.Errorf("plugin accepted %s", raw)
		}
	}
}

func TestResolveSharePageExtractsRelativeM3U8(t *testing.T) {
	origFetch, origWrap := sharePageFetch, mediaRelayWrap
	defer func() { sharePageFetch, mediaRelayWrap = origFetch, origWrap }()
	sharePageFetch = func(ctx context.Context, raw string) (string, string, error) {
		return `<html><script>const url = "/20230319/31557_6dd72f0f/index.m3u8?sign=abc123";</script></html>`, "https://vip.example.com/share/xyz", nil
	}
	var gotURL string
	var gotHeaders map[string]string
	mediaRelayWrap = func(ctx context.Context, raw string, headers map[string]string, _ bool) (string, error) {
		gotURL, gotHeaders = raw, headers
		return "http://127.0.0.1:12345/m/test", nil
	}
	c := &apiClient{}
	d := searchResult{Episodes: []string{"https://vip.example.com/share/xyz"}}
	cached := d
	if err := c.resolveTVBoxEpisode(context.Background(), &d, 0); err != nil {
		t.Fatal(err)
	}
	if cached.Episodes[0] != "https://vip.example.com/share/xyz" {
		t.Error("resolving a share replaced the cached link with a temporary relay")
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
	mediaRelayWrap = func(context.Context, string, map[string]string, bool) (string, error) { return local, nil }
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

func TestResolveSharePlaylistCandidates(t *testing.T) {
	orig := sharePageFetch
	defer func() { sharePageFetch = orig }()
	const origin = "https://site.example"
	const page = origin + "/share/one"
	const signed = "/video/main.M3U8?sig=A%2Bb+c%3D&x=1&x=2#part"
	const proxy = "/proxy?url=https://cdn.example/v.m3u8&sig=a%2Bb"
	const encoded = "/api?url=https%3A%2F%2Fcdn.example%2Fv.m3u8%3Fx%3D1&sig=abc"
	for _, tc := range []struct{ html, want string }{
		{`const url = "/cover.m3u8.png"; let vid = "/main.mp4"`, origin + "/main.mp4"},
		{`<script>player_a={"url":"/preview.m3u8.html"}</script> "https://cdn.example/main.m3u8"`, "https://cdn.example/main.m3u8"},
		{`"https://cdn.example/preview.m3u8.png" "` + signed + `"`, origin + signed},
		{`"/preview.m3u8.html" "/real.m3u8"`, origin + "/real.m3u8"},
		{`"https://cdn.example` + signed + `"`, "https://cdn.example" + signed},
		{`"` + proxy + `"`, origin + proxy},
		{`const url = "` + encoded + `"`, origin + encoded},
		{`var url="/poster?title=demo.m3u8"; var vid="/real.mp4"`, origin + "/real.mp4"},
		{`"/preview#test.m3u8" "/image.m3u8.jpg" "/proxy?url=video.m3u8.html"`, ""},
		{`"https://cdn.example/index.html?ref=https://other.example/demo.m3u8"`, ""},
		{`"/proxy?url=http://127.0.0.1/local.m3u8"`, ""},
		{`<video src="/movie.m3u8?sig=a%2Bb&amp;t=2&#38;lang=zh"></video>`, origin + "/movie.m3u8?sig=a%2Bb&t=2&lang=zh"},
		{`<video poster="/cover.png"><SOURCE type="video/mp4" SRC='episode.mp4?sig=one&amp;b=two'></video>`, origin + "/share/episode.mp4?sig=one&b=two"},
		{`<video src="http://127.0.0.1/bad.m3u8"><source src=/real.m3u8></video>`, origin + "/real.m3u8"},
		{`<script>player_a={"title":"<b>episode</b>","url":"main.mp4"}</script>`, origin + "/share/main.mp4"},
		{`const url = "/v.m3u8?token=A&amp;B"`, origin + "/v.m3u8?token=A&amp;B"},
		{`<!-- <script>var url="/stale.mp4"</script> --><video src="/main.mp4">`, origin + "/main.mp4"},
		{`<!-- <script>player_x={"url":"/stale.m3u8"}</script> --><source src="/main.mp4">`, origin + "/main.mp4"},
		{`<!-- https://old.example/a.m3u8 --> "/main.m3u8"`, origin + "/main.m3u8"},
		{`<script>// const url="/stale.mp4"
			const url="/main.mp4"</script>`, origin + "/main.mp4"},
		{`<script>/* const vid="/expired.m3u8" */
			player_1={"url":"main.mp4"}; // trailing comment</script>`, origin + "/share/main.mp4"},
		{`<script>/* https://old.example/ad.m3u8 */ play("/real.m3u8")</script>`, origin + "/real.m3u8"},
		{`<script>var str="x\\"; // https://old.example/preview.m3u8
			play("/real.m3u8")</script>`, origin + "/real.m3u8"},
		{`<script>let title="abc\"//keep"; // var url="/old.m3u8"
			let vid="//cdn.example/main.m3u8?sig=a//b/*c*/"</script>`, "https://cdn.example/main.m3u8?sig=a//b/*c*/"},
		{`<script>let/*old*/url = /*old*/"/live.mp4"</script>`, origin + "/live.mp4"},
		{`<script>var re=/https?:\/\//; let url="/live.mp4"</script>`, origin + "/live.mp4"},
		{`<script>// player_1={"url":"/expired.m3u8"}</script><video src="/main.mp4"></video>`, origin + "/main.mp4"},
		{`<script>/* broken block comment https://old.example/a.m3u8</script>`, ""},
		{`https://cdn.example/main.m3u8?sig=a//b`, "https://cdn.example/main.m3u8?sig=a//b"},
		{`<script type="text/plain">https://cdn.example/main.m3u8?sig=a//b</script>`, "https://cdn.example/main.m3u8?sig=a//b"},
		{`<script>play("../stream/main.m3u8?token=a%2Bb")</script>`, origin + "/stream/main.m3u8?token=a%2Bb"},
		{`<script>load("main.m3u8?token=a%2Bb")</script>`, origin + "/share/main.m3u8?token=a%2Bb"},
		{`<script>load("https:\/\/cdn.example\/main.m3u8?token=a%2Bb\u0026t=2")</script>`, "https://cdn.example/main.m3u8?token=a%2Bb&t=2"},
		{`<script>load("https://cdn.example/main.m3u8?token=a%2Bb\u0026t=2")</script>`, "https://cdn.example/main.m3u8?token=a%2Bb&t=2"},
		{`<script>load("..\/proxy?url=https:\/\/cdn.example\/main.m3u8\u0026t=2")</script>`, origin + "/proxy?url=https://cdn.example/main.m3u8&t=2"},
		{`<script>load("http:\/\/127.0.0.1\/hidden.m3u8")</script>`, ""},
		{`<script>load("javascript:bad.m3u8")</script>`, ""},
		{`<img src="https://cdn.example/cover.m3u8"><video poster="/cover.m3u8"></video>`, ""},
		{`<style>div{background:url("https://cdn.example/bg.m3u8")}</style> "/main.m3u8"`, origin + "/main.m3u8"},
		{`<picture><source src="/thumb.m3u8"></picture><video src="/main.mp4"></video>`, origin + "/main.mp4"},
		{`<audio><source src="/audio.m3u8"></audio><video src="/main.mp4"></video>`, origin + "/main.mp4"},
		{`<video poster="/cover.m3u8" data-src="../main.m3u8?sig=a%2Bb&amp;t=2"></video>`, origin + "/main.m3u8?sig=a%2Bb&t=2"},
		{`<a href="/main.m3u8?a=1&amp;b=2">play</a>`, origin + "/main.m3u8?a=1&b=2"},
		{`<div data-url="//cdn.example/v.m3u8?x=1&amp;y=2"></div>`, "https://cdn.example/v.m3u8?x=1&y=2"},
		{`<video src="/fallback.mp4"></video><script>let url="/main.m3u8"</script>`, origin + "/main.m3u8"},
		{`<script>let url="/main.m3u8?sig=1<!--x-->&t=2"</script>`, origin + "/main.m3u8?sig=1<!--x-->&t=2"},
		{`<meta content="https://cdn.example/v.m3u8?a=1&amp;b=2" property="og:video:url">`, "https://cdn.example/v.m3u8?a=1&b=2"},
		{`<meta property="og:image" content="https://cdn.example/image.m3u8">`, ""},
		{`<video data-src="/main.m3u8" data-url="/info.html"></video>`, origin + "/main.m3u8"},
		{`<source src="/audio.m3u8" type="audio/mpeg"><source src="/main.m3u8">`, origin + "/main.m3u8"},
		{`<link href="/thumb.m3u8" rel="preload" as="image"><a href="/main.m3u8">Play</a>`, origin + "/main.m3u8"},
		{`<video data-src="/placeholder.m3u8" src="/main.m3u8"></video>`, origin + "/main.m3u8"},
		{`<video data-setup='{"sources":[{"src":"https://cdn.example/main.m3u8?a=1&amp;b=2"}]}'></video>`, "https://cdn.example/main.m3u8?a=1&b=2"},
		{`<video data-setup='{"sources":[{"src":"/a.m3u8","type":"audio/mp4"},{"src":"/main.mp4"}]}'></video>`, origin + "/main.mp4"},
		{`<script>player_old={};init()</script><script>player_ok={"url":"../main.mp4"}</script>`, origin + "/main.mp4"},
		{`<script>player_old={"url":"/old.m3u8"};init()</script><script>player_ok={"url":"/main.mp4"}</script>`, origin + "/main.mp4"},
		{`<script>player_bad={"url":"/pic.m3u8.png"}</script>
			<script>player_ok={
				"url":"https:\/\/cdn.example\/movie.mp4?sign=1\u0026t=2"
			};</script>`, "https://cdn.example/movie.mp4?sign=1&t=2"},
		{`var url = "https:\/\/cdn.example\/v.m3u8?sign=1\u0026t=2"`, "https://cdn.example/v.m3u8?sign=1&t=2"},
		{`<script>player_a={"url":"https://cdn.example/v.m3u8?sig=a\u0026x=2"};</script>`, "https://cdn.example/v.m3u8?sig=a&x=2"},
	} {
		sharePageFetch = func(context.Context, string) (string, string, error) {
			return tc.html, page, nil
		}
		got, headers, err := resolveShareMediaURL(t.Context(), page)
		if got != tc.want || (err == nil) != (tc.want != "") || (err == nil && headers["Referer"] != page) {
			t.Errorf("%s got %q, %v, %v, want %q", tc.html, got, headers, err, tc.want)
		}
	}
}
