package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Feed identical responses to the ported upstream Client.Play and the actual
// GoTube episode resolver. Synthetic CDN URLs must never be fetched.
func TestVODClientPlaybackParity(t *testing.T) {
	const cdn = "https://media.example/第 1集/片%20名.mp4?sig=a%2Bb&c=100%"
	const encoded = "https://media.example/%E7%AC%AC%201%E9%9B%86/%E7%89%87%20%E5%90%8D.mp4?sig=a%2Bb&c=100%25"
	const ref = "https://ref.example/"
	const guest = "https://video.pds.uc.cn/file.mp4"
	accel := "http://127.0.0.1:5266?url=" + url.QueryEscape("https://media.example/x.mp4?key=%2F") + "&header=" + url.QueryEscape("{\"Referer\":\""+ref+"\"}")
	for _, tc := range []struct{ name, raw, want, referer string }{
		{"signed", cdn, encoded, ""},
		{"uc", guest, guest, "https://drive.uc.cn/\\"},
		{"inline", "https://media.example/a.mp4@Headers={\"Referer\":\"" + ref + "\"}", "https://media.example/a.mp4", ref},
		{"accelerator", accel, "https://media.example/x.mp4?key=%2F", ref},
		{"base64", "http://127.0.0.1:10079/p/32/null/262144/" + base64.RawURLEncoding.EncodeToString([]byte(accel)) + "/file.mp4", "https://media.example/x.mp4?key=%2F", ref},
		{"dovi", "http://127.0.0.1:10078/dovi/stream.mkv?u=" + url.QueryEscape(guest), guest, "https://drive.uc.cn/\\"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			p := testVOD(t, func(r *http.Request) string {
				calls++
				if r.URL.Host != "t4.example" || r.URL.Query().Get("play") != "episode+1" || r.URL.Query().Get("flag") != "hls" {
					t.Fatal(r.URL)
				}
				b, _ := json.Marshal(map[string]any{"url": tc.raw, "header": map[string]string{"User-Agent": "TV"}, "parse": 0})
				return string(b)
			})
			s := tvbox.Site{Key: "t4", Type: tvbox.SiteT4, API: "https://t4.example/api"}
			up, err := p.siteReader(s).Play(t.Context(), s, "hls", "episode+1")
			if err != nil {
				t.Fatal(err)
			}
			got, err := p.resolveEpisode(t.Context(), &tvbox.LoadedConfig{}, vodPage{site: s}, "film", "hls", tvbox.Episode{URL: "episode+1"}, "https://app.example")
			if err != nil || got.media != tc.want || got.media != up.URL || !maps.Equal(got.headers, up.Headers) || got.headers["Referer"] != tc.referer || calls != 2 {
				t.Fatalf("upstream=%+v GoTube=%+v err=%v calls=%d", up, got, err, calls)
			}
		})
	}
}

func TestVODWrappedQualityIsolation(t *testing.T) {
	const first = "https://cdn.example/one.mp4"
	const second = "https://cdn.example/two.mp4"
	raw := "http://127.0.0.1:5266?url=" + url.QueryEscape(first) + "&header=" + url.QueryEscape("{\"Referer\":\"first\",\"Authorization\":\"deny\",\"Cookie\":\"deny\"}")
	other := second + "@Headers={\"Origin\":\"second\"}###TS:0@Headers={\"User-Agent\":\"app\",\"Cookie\":\"deny\"}"
	body, _ := json.Marshal(map[string]any{"url": []string{"HD", raw, "duplicate", first, "SD", other}})
	p := testVOD(t, func(*http.Request) string { return string(body) })
	s := tvbox.Site{Type: tvbox.SiteT4, API: "https://t4.example/api"}
	r, err := p.episodeResolver(t.Context(), &tvbox.LoadedConfig{}, vodPage{site: s}, "id", "route", tvbox.Episode{URL: "opaque"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	r.preferred = "SD"
	v, err := r.next(t.Context(), p, "https://app.example", seen)
	if err != nil || len(r.choices) != 2 || r.qualityLabel() != "SD" || v.media != second || !maps.Equal(v.headers, map[string]string{"User-Agent": "app", "Origin": "second"}) {
		t.Fatal(err, v, r.choices)
	}
	v, err = r.next(t.Context(), p, "https://app.example", seen)
	if err != nil || v.media != first || !maps.Equal(v.headers, map[string]string{"Referer": "first"}) {
		t.Fatal(err, v)
	}
	if _, err = r.next(t.Context(), p, "https://app.example", seen); !errors.Is(err, errVODParse) {
		t.Fatal(err)
	}
	v, err = r.selectQuality(t.Context(), p, r.choices[1].URL, "https://app.example")
	if err != nil || v.media != second || v.headers["Referer"] != "" {
		t.Fatal(err, v)
	}
}

func TestVODInlineHeaderLimit(t *testing.T) {
	_, headers := playbackAddress("https://cdn.example/a.mp4@User-Agent=" + strings.Repeat("a", 1025) + "@Accept=*/*")
	if !maps.Equal(headers, map[string]string{"Accept": "*/*"}) {
		t.Fatal(headers)
	}
}

func TestVODUntrustedWrapperNeverDials(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string { t.Fatalf("unexpected dial %v", r.URL); return "" })
	for _, inner := range []string{"http://127.0.0.1:9979/proxy?type=dwnz", "https://127.0.0.1/video.mp4", "https://192.168.1.1/video.mp4", "https://name:pass@cdn.example/x.mp4", "file:///video"} {
		wrapped := "http://127.0.0.1:10078/dovi/a?u=" + url.QueryEscape(inner)
		_, err := p.resolveEpisode(t.Context(), &tvbox.LoadedConfig{}, vodPage{site: tvbox.Site{Type: tvbox.SiteCMSJSON}}, "id", "route", tvbox.Episode{URL: wrapped}, "https://app.example")
		if !errors.Is(err, errVODParse) {
			t.Fatal(inner, err)
		}
	}
}

func TestVODDirectAfterParserFailure(t *testing.T) {
	const direct = "https://media.example/one.m3u8"
	for _, tc := range []struct {
		input, marker string
		allowed       bool
	}{{direct, "parse", true}, {direct, "jx", false}, {"https://page.example/watch", "parse", false}} {
		calls := 0
		p := testVOD(t, func(req *http.Request) string {
			if req.URL.Host == "parse.example" {
				calls++
				return "{}"
			}
			b, _ := json.Marshal(map[string]any{tc.marker: 1, "url": tc.input, "playUrl": "json:https://parse.example/?url="})
			return string(b)
		})
		s := tvbox.Site{Type: tvbox.SiteT4, API: "https://t4.example/api"}
		got, err := p.resolveEpisode(t.Context(), &tvbox.LoadedConfig{}, vodPage{site: s}, "id", "route", tvbox.Episode{URL: "opaque"}, "https://app.example")
		if calls != 1 || (err == nil) != tc.allowed || err == nil && got.media != direct {
			t.Fatal(tc, got, err, calls)
		}
	}
}

func TestDesktopControlQualities(t *testing.T) {
	const body = `{"data":{"url":[{"name":"HD","url":"http://127.0.0.1:9978/proxy?type=dwnz","header":{"User-Agent":"HD only"}},"SD","https://cdn.example/sd.mp4","failed","http://127.0.0.1:9979/proxy?type=dwnz"]}}`
	got := desktopControlReply(t.Context(), body, func(ctx context.Context, raw string) (string, map[string]string, error) {
		if strings.Contains(raw, ":9979") {
			return "", nil, errSpider
		}
		return "https://cdn.example/hd.mp4", map[string]string{"Referer": "https://ref.example/", "Cookie": "secret"}, nil
	})
	reply, ok := decodePlayback([]byte(got))
	choices := reply.directChoices(nil, false)
	if !ok || strings.Contains(got, "secret") || len(choices) != 2 || choices[0].url != "https://cdn.example/hd.mp4" || !maps.Equal(choices[0].headers, map[string]string{"User-Agent": "HD only", "Referer": "https://ref.example/"}) || len(choices[1].headers) != 0 {
		t.Fatal(got, choices)
	}
}
