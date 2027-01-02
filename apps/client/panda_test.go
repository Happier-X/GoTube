package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestBuiltinDefaultSearch(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string {
		if r.URL.Host == "www.ikanpp.com" {
			return "{}"
		}
		if r.URL.Query().Get("ids") != "" {
			return `{"list":[{"vod_id":"7","vod_name":"心诉","vod_year":"2026"}]}`
		}
		return `{"list":[{"vod_id":"7","vod_name":"心诉","vod_year":"2026","vod_play_from":"正片","vod_play_url":"第4集$https://cdn.example/4.mp4"}]}`
	})
	var items []searchResult
	p.searchBuiltins(t.Context(), "心诉", func(batch []searchResult) { items = batch })
	if len(items) != len(pandaConfig(pandaGroups[1]).Sites) || !hasBuiltin(items) {
		t.Fatal("missing built-in results", len(items))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	p.searchBuiltins(ctx, "旧关键词", func([]searchResult) { t.Error("published canceled results") })
	station := searchResult{Source: "site", SourceName: "饭太硬", Title: "心诉", Year: "2026", ID: "7"}
	for _, phone := range []bool{false, true} {
		a := &app{router: ui.NewRouter("/search"), api: newAPIClient("https://site.example", "test"),
			aggregateSearch: ui.NewSignal(true), exactSearch: ui.NewSignal(false),
			submittedQuery: ui.NewSignal("心诉"), searched: ui.NewSignal(true), busy: ui.NewSignal(false),
			results: ui.NewSignalFunc([]searchResult{station}, nil), builtinResults: ui.NewSignalFunc(items[:1], nil)}
		label := "心诉"
		if phone {
			a.mobileConfig = ui.NewSignal(androidHomeConfig{})
			label = "心诉 2026 · 2 个片源"
		}
		tt := newTestUI(t, func() { ui.Column().Children(a.searchResultsView) }, 430, 900)
		defer tt.Close()
		if err := tt.Click(label); err != nil {
			t.Fatal(phone, err, tt.Texts())
		}
		tt.Advance(time.Second)
		if phone {
			if a.router.Location() != watchPath(station, false) || tt.HasExactText("选择片源") {
				t.Fatal("mixed card did not start the best source", a.router.Location())
			}
			continue
		}
		a.builtinResults.Set(items)
		tt.Advance(time.Second)
		if !tt.HasText(items[0].SourceName) {
			t.Fatal(tt.Texts())
		}
		film, err := p.film(t.Context(), pandaHit(items[0]))
		if err != nil {
			t.Fatal(err)
		}
		a.playPandaChoice(film, []searchResult{station, items[0]})
		entry := a.vodNav.find("1")
		if a.router.Path() != "/play/local/1/vod/start" || entry == nil || entry.cursor.film != film ||
			len(a.results.Peek()) != 1 || hasBuiltin(a.results.Peek()) {
			t.Fatal("incorrect binding or account result pollution", a.router.Path())
		}
		for _, alt := range film.alternatives {
			if !pandaBuiltin(alt.source.sel.sub) {
				t.Fatal("account source entered local playback")
			}
		}
		if entry.cursor.episode().URL != "https://cdn.example/4.mp4" {
			t.Fatal("lost inline episode")
		}
		a.clearResultLists()
		if len(a.builtinResults.Peek()) != 0 {
			t.Fatal("stale builtins")
		}
	}
}

func TestPandaSearchAndEpisode(t *testing.T) {
	ctx := t.Context()
	p := vodProfile{dir: t.TempDir(), http: newCMSHTTP()}
	p.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.URL.Scheme != "https" {
			t.Error("unexpected credentials")
		}
		if r.URL.Host != "www.ikanpp.com" {
			if r.Header.Get("Cookie") != "" {
				t.Error("unexpected cookies")
			}
			resp := updateResponse(200, `{"list":[{"vod_id":"a","vod_name":"心诉","vod_year":"2026","vod_play_from":"m3u8","vod_play_url":"第4集$https://media.example/4.mp4"}]}`)
			resp.Request = r
			return resp, nil
		}
		if r.URL.Path != "/api/play" && r.Header.Get("Cookie") != "" {
			t.Error("session reused")
		}
		switch r.URL.Path {
		case "/search", "/", "/tv":
			return updateResponse(200, `<a href="/title/ik1"><img alt="心诉" src="/one.jpg"></a><script>self.__next_f.push([1,"7:{\"initialResults\":[{\"vod_id\":\"ik1\",\"vod_name\":\"心诉\",\"vod_year\":2026}]}"])</script>`), nil
		case "/title/ik1":
			return updateResponse(200, `<script type="application/ld+json">{"@type":"TVSeries","name":"心诉","datePublished":"2026"}</script>`), nil
		case "/api/lines":
			if r.URL.Query().Get("wait") == "" {
				return updateResponse(200, `{"pending":true}`), nil
			}
			return updateResponse(200, `{"defaultSeason":1,"lines":[{"sourceId":"official:b","season":2,"episodes":[{"name":"第1集","url":"/api/play?line=official:b&exact=1"}]},{"sourceId":"official:a","sourceName":"高清","episodes":[{"name":"第4集","url":"/api/play?line=official%3Aa&exact=1"},{"name":"其他","url":"https://bad.example/api/play?line=official:a&exact=1"}]}]}`), nil
		case "/__fortress/play-session":
			if r.Method != "POST" {
				t.Error(r.Method)
			}
			resp := updateResponse(200, `{"ok":true}`)
			resp.Header.Set("Set-Cookie", "session=fixture; Path=/; Secure")
			return resp, nil
		case "/api/play":
			if r.Header.Get("Cookie") != "session=fixture" || r.URL.Query().Get("line") != "official:a" {
				t.Error("missing session or wrong line")
			}
			return updateResponse(200, `{"line":"official:a","url":"https://media.example/4.mp4","header":{"Cookie":"never"}}`), nil
		}
		t.Error(r.URL.Path)
		return nil, errCMS
	})
	res, err := p.search(ctx, tvbox.State{Subscriptions: pandaGroups}, "心诉")
	if err != nil || res.completed != 10 || len(res.groups) != 1 || len(res.groups[0].items) != 10 {
		t.Fatalf("%v %+v", err, res)
	}
	for _, h := range res.hits(res.groups[0]) {
		if !h.available(tvbox.State{}) || h.item.Year != "2026" {
			t.Fatal(h.item)
		}
		film, err := p.film(ctx, h)
		if err != nil || len(film.detail.Routes) != 1 || len(film.detail.Routes[0].Episodes) != 1 {
			t.Fatal(film, err)
		}
		line := film.detail.Routes[0]
		if line.Episodes[0].Name != "第4集" {
			t.Fatal(line)
		}
		v, err := p.resolveEpisode(ctx, h.source.sel.cfg, h.source.page, h.item.ID, line.Flag, line.Episodes[0], "https://site.example")
		if err != nil || v.media != "https://media.example/4.mp4" || v.headers["Cookie"] != "" {
			t.Fatal(v, err)
		}
		if _, err = p.reopen(ctx, tvbox.State{}, film.bookmark()); err != nil {
			t.Fatal(err)
		}
	}
	sel := &vodSelection{sub: pandaGroups[0], cfg: pandaConfig(pandaGroups[0])}
	home, err := p.browse(ctx, sel, vodPage{site: sel.cfg.Sites[0]})
	if err != nil || len(home.categories) != 4 || len(home.items) != 1 {
		t.Fatal(home, err)
	}
	if len(tvbox.NewStore(p.dir).LoadState().Subscriptions) != 0 {
		t.Fatal("builtins persisted")
	}
}
func TestPandaScopes(t *testing.T) {
	for _, path := range []string{"//remote.example/api/play?line=official:a&exact=1", "/api/play?line=official:a&exact=0", "/api/play?line=official:a&line=other&exact=1"} {
		if (ikanEntry{"ik1", "official:a", path}).valid() {
			t.Fatal(path)
		}
	}
	if pandaBuiltin(tvbox.Subscription{ID: pandaGroups[0].ID, URL: "https://site.example"}) {
		t.Fatal("forged builtin")
	}
}

func TestPandaDeniedCanSelectOtherSource(t *testing.T) {
	p := vodProfile{http: newCMSHTTP()}
	p.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) { return updateResponse(http.StatusForbidden, ""), nil })
	var hits []vodHit
	for _, sub := range pandaGroups {
		cfg := pandaConfig(sub)
		hits = append(hits, vodHit{source: vodSource{sel: &vodSelection{sub: sub, cfg: cfg}, page: vodPage{site: cfg.Sites[0]}}, item: searchResult{Title: "心诉", ID: "ik1", Year: "2026"}})
	}
	if _, err := p.film(t.Context(), hits[0]); err != errIkanDenied {
		t.Fatal(err)
	}
	a := &app{router: ui.NewRouter("/")}
	a.openLocalFilm(hits[0], hits)
	tt := newTestUI(t, func() { ui.Column().Children(func() { a.pandaDetailOptions(hits[0], hits) }) }, 360, 700)
	defer tt.Close()
	tt.Advance(time.Second)
	if err := tt.Click("量子资源"); err != nil || a.router.Path() != "/detail/local/2/vod" || a.vodNav.find("2").hit.source.page.site.Key != "lzi" {
		t.Fatal(err, a.router.Path())
	}
}
func TestPandaTabs(t *testing.T) {
	a := &app{store: &deviceStore{dir: t.TempDir()}, api: newAPIClient("https://site.example", ""), router: ui.NewRouter("/")}
	a.openPanda("心诉")
	if a.router.Path() != "/panda" || strings.Contains(a.router.Query("pick"), "心诉") || a.vodNav.find(a.router.Query("pick")).query != "心诉" {
		t.Fatal("wrong route")
	}
	tt := newTestUI(t, func() { a.pandaPage("") }, 390, 800)
	defer tt.Close()
	tt.Advance(time.Second)
	if !tt.HasText("爱看（官方）") || !tt.HasText("量子资源") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("爱看官方"); err != nil || tt.HasText("量子资源") {
		t.Fatal(err, tt.Texts())
	}
	if err := tt.Click("第三方片源"); err != nil || tt.HasText("爱看（官方）") {
		t.Fatal(err, tt.Texts())
	}
}
