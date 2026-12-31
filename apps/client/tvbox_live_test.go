package main

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestLiveDirectory(t *testing.T) {
	const endpoint = "https://list.example/live/"
	lib, err := publicLibrary(endpoint, livePlaylist)
	if err != nil {
		t.Fatal(err)
	}
	client := newCMSHTTP()
	var body string
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.String() != endpoint || r.Header.Get("Cookie") != "" {
			t.Fatal(r)
		}
		res := updateResponse(200, body)
		res.Request = r
		return res, nil
	})
	page := libraryPage{lib: lib}
	body = `新闻,#genre#
央视,https://cdn.example/a#https://cdn.example/b$备份
央视,https://cdn.example/a
隐藏,https://127.0.0.1/a#http://cdn.example/c
体育,#genre#
赛事,https://cdn.example/d`
	if _, err := page.fetch(t.Context(), client, ""); err != nil || len(page.groups) != 2 || len(page.groups[0].Channels) != 1 || len(page.groups[0].Channels[0].URLs) != 2 {
		t.Fatal(err, page.groups)
	}
	q := ui.NewSignal("")
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			liveDirectory(page.groups, q, ui.NewSignal(false), ui.NewSignal(50), func(line liveLine) { page.line = &line })
		})
	}, 390, 844)
	defer tt.Close()
	q.Set("央视")
	tt.Advance(time.Second)
	if tt.HasText("赛事") || tt.Click("央视 · 线路 2") != nil {
		t.Fatal(tt.Texts())
	}
	video, err := page.fetch(t.Context(), client, "")
	if err != nil || video == nil || !video.live || video.media != "https://cdn.example/b" {
		t.Fatal(err, video)
	}
	page = libraryPage{lib: lib}
	body = `#EXTM3U
#EXTINF:-1 group-title="体育",赛事
#EXTVLCOPT:http-user-agent=TestTV
https://cdn.example/live|Cookie=bad`
	if _, err := page.fetch(t.Context(), client, ""); err != nil {
		t.Fatal(err)
	}
	ch := page.groups[0].Channels[0]
	if ch.Group != "体育" || ch.Headers["User-Agent"] != "TestTV" || len(ch.Headers) != 1 {
		t.Fatal(ch)
	}
	body = "隐藏,https://127.0.0.1/stream"
	if _, err := page.fetch(t.Context(), client, ""); err == nil {
		t.Fatal("private stream")
	}
}

func TestLiveSubscription(t *testing.T) {
	const endpoint = "https://list.example/config/main.json"
	lib, err := publicLibrary(endpoint, livePlaylist)
	if err != nil {
		t.Fatal(err)
	}
	page := libraryPage{lib: lib}
	client := newCMSHTTP()
	requests := 0
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests++
		if r.Method != "GET" || r.Host != r.URL.Host || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatalf("unexpected request to %v", r.URL)
		}
		var body string
		switch r.URL.String() {
		case endpoint:
			body = `{
 // A mixed subscription should never fetch the spider or VOD sites.
 "spider":"https://plugins.example/spider.jar",
 "sites":[{"api":"https://vod.example/"}],
 "lives":[
 {"name":"本地台","url":"./tv.txt","ua":"Player","header":{"Cookie":"bad","Authorization":"bad","Host":"other.example"}},
 {"name":"无效","url":"http://cdn.example/unsafe"},
 {"name":"内网","url":"https://127.0.0.1/unsafe"},
 {"name":"带参数","url":"https://list.example/a?token=bad"},
 {"group":"新闻","channels":[{"name":"国际","urls":["proxy://do=live&type=txt&ext=https://other.example/tv.txt"]},
 {"name":"晚间","urls":["https://cdn.example/evening","file:///bad"]}]}
 ]}`
		case "https://list.example/config/tv.txt":
			if r.UserAgent() != "Player" {
				t.Fatal(r.UserAgent())
			}
			body = "地方,https://cdn.example/local"
		case "https://other.example/tv.txt":
			if r.UserAgent() == "Player" {
				t.Fatal("source header leaked")
			}
			body = "国际,https://cdn.example/world"
		default:
			t.Fatal(r.URL)
		}
		res := updateResponse(200, body)
		res.Request = r
		return res, nil
	})
	fetch := func() {
		t.Helper()
		if _, err := page.fetch(t.Context(), client, ""); err != nil {
			t.Fatal(err)
		}
	}
	fetch()
	if requests != 1 || len(page.sources) != 3 || len(page.groups) != 0 {
		t.Fatal(requests, page.sources)
	}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			liveSources(page.sources, ui.NewSignal(false), ui.NewSignal(1), func(src tvbox.LiveSource) { page.selected = &src })
		})
	}, 390, 844)
	defer tt.Close()
	if tt.HasText("内置直播") || tt.Click("显示更多") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	for i, label := range []string{"本地台 · list.example", "国际 · other.example", "内置直播"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		fetch()
		if len(page.groups) != 1 || len(page.groups[0].Channels) != 1 {
			t.Fatal(page.groups)
		}
		ch := page.groups[0].Channels[0]
		if ch.Name != []string{"地方", "国际", "晚间"}[i] || len(ch.URLs) != 1 {
			t.Fatal(ch)
		}
		if i == 0 && (ch.Headers["User-Agent"] != "Player" || len(ch.Headers) != 1) {
			t.Fatal(ch.Headers)
		}
	}
	if requests != 3 {
		t.Fatal(requests)
	}
}

func TestLiveDepotSwitch(t *testing.T) {
	const root = "https://list.example/tv/main.json"
	const nested = "https://other.example/lines/main.json"
	const backup = "https://other.example/lines/two.txt"
	lib, err := publicLibrary(root, livePlaylist)
	if err != nil {
		t.Fatal(err)
	}
	page := libraryPage{lib: lib, dir: "/"}
	var requests []string
	client := newCMSHTTP()
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.Host != r.URL.Host || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Fatal(r)
		}
		requests = append(requests, r.URL.String())
		var res *http.Response
		switch r.URL.String() {
		case root:
			res = updateResponse(200, `{"urls":[
				{"url":"http://bad.example/x"},{"url":"file:///x"},{"url":"https://127.0.0.1/x"},
				{"url":"https://bad.example/x?token=x"},{"url":"https://user@bad.example/"},
				{"name":"故障","url":"./bad"}],
				"storeHouse":[{"sourceName":"地区","sourceUrl":"https://other.example/lines/main.json"}]}`)
		case "https://list.example/tv/bad":
			res = updateResponse(503, "")
		case nested:
			res = updateResponse(200, `{"urls":[{"name":"一","url":"./one"},{"name":"二","url":"./two.txt"}]}`)
		case "https://other.example/lines/one":
			res = updateResponse(200, `{"lives":[{"url":"./tv.txt","ua":"MyPlayer"}]}`)
		case "https://other.example/lines/tv.txt":
			if r.UserAgent() != "MyPlayer" {
				t.Fatal(r.UserAgent())
			}
			res = updateResponse(200, "第一台,https://cdn.example/a")
		case backup:
			if r.UserAgent() == "MyPlayer" {
				t.Fatal("leaked source header")
			}
			res = updateResponse(200, "第二台,https://cdn.example/b")
		default:
			t.Fatal(r.URL)
		}
		res.Request = r
		return res, nil
	})
	fetch := func(p *libraryPage) {
		t.Helper()
		if _, err := p.fetch(t.Context(), client, ""); err != nil {
			t.Fatal(err)
		}
	}
	fetch(&page)
	if !page.switched || len(page.depots) != 3 || page.depotURL != page.depots[1].URL || len(page.sources) != 1 || len(page.groups) != 0 || requests[len(requests)-1] != "https://other.example/lines/one" {
		t.Fatal(requests, page)
	}
	page.selected = &page.sources[0]
	fetch(&page)
	if len(page.groups) != 1 || page.groups[0].Channels[0].Name != "第一台" {
		t.Fatal(page.groups)
	}
	var next libraryPage
	tt := newTestUI(t, func() {
		ui.Column().Children(func() { liveDepots(&page, ui.NewSignal(false), func(p libraryPage) { next = p }) })
	}, 390, 844)
	defer tt.Close()
	if !tt.HasText("已自动切换至 地区 · 一 · other.example") || tt.Click("切换仓库") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if err := tt.Click("3 · 地区 · 二 · other.example"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if next.selected != nil || next.groups != nil || next.depotURL != page.depots[2].URL {
		t.Fatal(next)
	}
	requests = nil
	fetch(&next)
	if next.switched || len(next.groups) != 1 || next.groups[0].Channels[0].Name != "第二台" || !slices.Equal(requests, []string{root, nested, backup}) {
		t.Fatal(requests, next)
	}
	// An explicit failed pick also falls back to the first working top-level depot.
	next = libraryPage{lib: lib, depotURL: page.depots[0].URL}
	fetch(&next)
	if !next.switched || next.depotURL != page.depotURL {
		t.Fatal(next)
	}
}

func TestLiveDepotFailure(t *testing.T) {
	lib, err := publicLibrary("https://list.example/root", livePlaylist)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []string{"redirect", "bad-json", "vod", "unsafe", "cycle", "cancel", "timeout", "all-fail"} {
		t.Run(test, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			client := newCMSHTTP()
			var roots, failures, backups int
			client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
				var res *http.Response
				switch r.URL.Path {
				case "/root":
					roots++
					res = updateResponse(200, `{"urls":[{"url":"./bad"},{"url":"./good"}]}`)
				case "/bad":
					failures++
					if failures > 3 {
						t.Fatal("nesting exceeded")
					}
					switch test {
					case "redirect":
						res = updateResponse(302, "重定向,https://cdn.example/invalid")
						res.Header.Set("Location", "https://redirect.example/other")
					case "bad-json", "all-fail":
						res = updateResponse(200, "{")
					case "vod":
						res = updateResponse(200, `{"sites":[{"api":"https://vod.example"}]}`)
					case "unsafe":
						res = updateResponse(200, "内网,https://127.0.0.1/x")
					case "cycle":
						res = updateResponse(200, `{"urls":[{"url":"./bad"}]}`)
					case "cancel":
						cancel()
						return nil, context.Canceled
					case "timeout":
						if _, ok := r.Context().Deadline(); !ok {
							t.Fatal("missing timeout")
						}
						return nil, context.DeadlineExceeded
					}
				case "/good":
					backups++
					res = updateResponse(200, "备用,https://cdn.example/good")
					if test == "all-fail" {
						res = updateResponse(503, "")
					}
				default:
					t.Fatal(r.URL)
				}
				res.Request = r
				return res, nil
			})
			p := libraryPage{lib: lib}
			if test == "all-fail" {
				p.depotURL = "https://list.example/good"
				p.groups = []tvbox.LiveGroup{{Name: "原目录"}}
			}
			_, err := p.fetch(ctx, client, "")
			if roots != 1 || failures == 0 {
				t.Fatal(roots, failures)
			}
			if test == "all-fail" {
				if err == nil || backups == 0 || len(p.groups) != 1 || p.groups[0].Name != "原目录" {
					t.Fatal(err, backups, p)
				}
			} else if test == "cancel" {
				if err == nil || backups != 0 {
					t.Fatal(err, backups)
				}
			} else if err != nil || !p.switched || backups != 1 || p.depotURL != "https://list.example/good" {
				t.Fatal(err, backups, p)
			}
		})
	}
}

func TestLiveTransport(t *testing.T) {
	transport := libraryRequest{"list.example", updateRoundTrip(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected network request"); return nil, nil }), true}
	for _, raw := range []string{"http://list.example/a", "https://other.example/a", "https://list.example/a?secret=x"} {
		req, _ := http.NewRequest("GET", raw, nil)
		if _, err := transport.RoundTrip(req); err == nil {
			t.Fatal(raw)
		}
	}
}
