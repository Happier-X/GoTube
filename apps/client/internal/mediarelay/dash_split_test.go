package mediarelay

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestSplitDASHRelay(t *testing.T) {
	const mpd = `<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static">
 <BaseURL>assets/</BaseURL><BaseURL>backup/</BaseURL>
 <Period start="PT0H0M0.000S"><BaseURL>episode/</BaseURL>
 <AdaptationSet mimeType="video/mp4" contentType="video" codecs="avc1.640028">
 <BaseURL>v/</BaseURL>
 <Representation codecs="hvc1" bandwidth="900"><BaseURL>hevc.mp4</BaseURL></Representation>
 <Representation bandwidth="200"><BaseURL>movie.mp4?a=1&amp;b=2</BaseURL>
 <SegmentBase presentationTimeOffset="0" indexRange="40-90"><Initialization range="0-39"/></SegmentBase></Representation>
 <Representation bandwidth="100"><BaseURL>low.mp4</BaseURL></Representation></AdaptationSet>
 <AdaptationSet contentType="audio"><BaseURL>../sound.m4a</BaseURL>
 <Representation mimeType="audio/mp4" codecs="opus" bandwidth="900"><BaseURL>other.mp4</BaseURL></Representation>
 <Representation mimeType="audio/mp4" codecs="mp4a.40.2" bandwidth="80"/></AdaptationSet>
 </Period></MPD>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://example.test/" {
			t.Errorf("missing referer on %s", r.URL)
		}
		switch r.URL.Path {
		case "/entry":
			http.Redirect(w, r, "/vod/main.mpd", 302)
		case "/vod/main.mpd":
			w.Write([]byte("\xef\xbb\xbf" + mpd))
		case "/vod/assets/episode/v/movie.mp4", "/vod/assets/sound.m4a":
			if r.Header.Get("Range") != "bytes=2-4" || r.Header.Get("Accept-Encoding") != "identity" {
				t.Errorf("file headers: %v", r.Header)
			}
			http.ServeContent(w, r, "media.mp4", time.Time{}, strings.NewReader("0123456789"))
		default:
			t.Errorf("unexpected path %v", r.URL)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	client := srv.Client()
	route := New(client, srv.URL+"/entry", map[string]string{"Referer": "https://example.test/"}, func(s string) bool { return strings.HasPrefix(s, srv.URL+"/") })
	v, a, err := route.SplitDASH(t.Context())
	if err != nil || v != srv.URL+"/vod/assets/episode/v/movie.mp4?a=1&b=2" || a != srv.URL+"/vod/assets/sound.m4a" {
		t.Fatal(v, a, err)
	}
	for _, source := range []string{v, a} {
		req := httptest.NewRequest("GET", "/", nil)
		req.Header.Set("Range", "bytes=2-4")
		w := httptest.NewRecorder()
		route.ServeSplitFile(w, req, source)
		if w.Code != 206 || w.Body.String() != "234" || w.Header().Get("Content-Range") != "bytes 2-4/10" {
			t.Fatal(w)
		}
		req.Header.Set("Range", "bytes=1-2,4-5")
		w = httptest.NewRecorder()
		route.ServeSplitFile(w, req, source)
		if w.Code != 416 {
			t.Fatal(w.Code)
		}
	}
	if route.source != srv.URL+"/entry" {
		t.Fatal("route mutated")
	}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if _, _, err := route.SplitDASH(t.Context()); err == nil {
		t.Fatal("redirect policy ignored")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := route.SplitDASH(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestSplitDASHRestrictions(t *testing.T) {
	const manifest = "https://example.test/movie.mpd"
	const doc = `<MPD><Period><AdaptationSet mimeType="video/mp4"><Representation><BaseURL>v.mp4</BaseURL></Representation></AdaptationSet><AdaptationSet mimeType="audio/mp4"><Representation><BaseURL>a.mp4</BaseURL></Representation></AdaptationSet></Period></MPD>`
	base, _ := url.Parse(manifest)
	route := New(nil, manifest, nil, func(s string) bool { return strings.HasPrefix(s, "https://example.test/") })
	if v, a, err := route.splitMPD([]byte(doc), base); err != nil || v != "https://example.test/v.mp4" || a != "https://example.test/a.mp4" {
		t.Fatal(v, a, err)
	}
	for _, tc := range [][2]string{
		{"<MPD>", `<MPD type="dynamic">`}, {"<MPD>", `<!DOCTYPE MPD><MPD>`}, {"</MPD>", "</MPD><MPD/>"},
		{"<Period>", "<Period/><Period>"}, {"<Period>", `<Period start="PT0.0001S">`},
		{"<Period>", `<Period xml:base="x/">`}, {"<Period>", `<Period xlink:href="other">`},
		{"<Period>", "<Period><SegmentTemplate/>"}, {"<Period>", "<Period><SegmentList/>"},
		{"<Representation>", "<Representation><ContentProtection/>"},
		{"<Representation>", `<Representation><SegmentBase presentationTimeOffset="1"/>`},
		{"<Representation>", `<Representation><SegmentBase indexRange="91-42"/>`},
		{"<Representation>", `<Representation><SegmentBase><Initialization range="5-"/></SegmentBase>`},
		{"v.mp4", "movie.mpd"}, {"v.mp4", "chunk.m4s"}, {"video/mp4", `video/mp4" codecs="encv`},
		{"<Representation>", `<Representation><SegmentBase><Initialization sourceURL="init.mp4"/></SegmentBase>`},
		{"v.mp4", "file:///x"}, {"v.mp4", "//other.test/v.mp4"}, {"v.mp4", "v.mp4#t=5"}, {"v.mp4", "dir/"}, {"v.mp4", "$Number$.mp4"},
		{"v.mp4", "a.mp4"}, {"audio/mp4", "audio/webm"}, {"video/mp4", `video/mp4" codecs="avc1,mp4a.40.2`},
	} {
		if v, a, err := route.splitMPD([]byte(strings.Replace(doc, tc[0], tc[1], 1)), base); err == nil || v != "" || a != "" {
			t.Errorf("accepted %q: %s %s", tc, v, a)
		}
	}
	w := httptest.NewRecorder()
	route.ServeSplitFile(w, httptest.NewRequest("GET", "/", nil), "https://other.test/file")
	if w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestSplitDASHSizeLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		w.Write([]byte(strings.Repeat(" ", maxMPD) + `<MPD><Period><AdaptationSet><Representation mimeType="video/mp4"><BaseURL>v.mp4</BaseURL></Representation><Representation mimeType="audio/mp4"><BaseURL>a.mp4</BaseURL></Representation></AdaptationSet></Period></MPD>`))
	}))
	defer srv.Close()
	route := New(srv.Client(), srv.URL+"/main.mpd", nil, func(string) bool { return true })
	if _, _, err := route.SplitDASH(t.Context()); err != errMPD {
		t.Fatal(err)
	}
}
