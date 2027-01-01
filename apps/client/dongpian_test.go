package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func dpFixture() *tvbox.VodDetail {
	d := &tvbox.VodDetail{Vod: tvbox.Vod{Title: "心诉", ID: "film"}}
	for _, route := range dpRoutes {
		d.Routes = append(d.Routes, tvbox.PlayRoute{Flag: route.name, Episodes: []tvbox.Episode{{URL: "four", Index: 3, Name: "第4集"}}})
	}
	return d
}
func TestDPNativePlayback(t *testing.T) {
	c := newDPClient(newAPIClient("https://site.example.org", "fixture"))
	c.site.http.Transport = dpSiteMock(t, func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		io.WriteString(w, `{"lines":[{"url":"https://media.example.org/media/s/id/stream.m3u8"}]}`)
		return w.Result(), nil
	})
	v, _, err := c.video(t.Context(), dpFixture(), 0, 0, "", "")
	if err != nil || v.title != "心诉 第4集" {
		t.Fatal(err)
	}
	scope := updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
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
