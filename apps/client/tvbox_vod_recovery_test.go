package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODSearchAndSwitch(t *testing.T) {
	const title = "星河"
	ctx := t.Context()
	p := testVOD(t, func(req *http.Request) string {
		q := req.URL.Query()
		switch req.URL.Host {
		case "a.example", "b.example":
			if q.Get("wd") == title {
				return `{"list":[{"vod_id":"9","vod_name":"星河 第二季","vod_year":"2026"},{"vod_id":"7","vod_name":"星河","vod_year":"2026"},{"vod_id":"7","vod_name":"星河","vod_year":"2026"},{"vod_id":"8","vod_name":"星河","vod_year":"2020"}]}`
			}
			if q.Get("ids") == "7" {
				if req.URL.Host == "a.example" {
					return `{"list":[{"vod_id":"7","vod_name":"星河","vod_play_from":"A$$$B","vod_play_url":"第1集$https://cdn.example/1.mp4#第2集$https://cdn.example/2.mp4$$$第02集$https://cdn.example/backup.mp4"}]}`
				}
				return `{"list":[{"vod_id":"7","vod_name":"星河","vod_year":"2026","vod_play_from":"C","vod_play_url":"预告$https://cdn.example/wrong.mp4#01$https://cdn.example/wrong.mp4#02$https://video.example/page"}]}`
			}
		case "parse-b.example":
			if q.Get("url") != "https://video.example/page" {
				t.Error(q)
			}
			return `{"url":"https://cdn.example/replacement.mp4"}`
		case "broken.example":
			return "invalid"
		}
		t.Error("unexpected request", req.URL)
		return ""
	})
	for _, name := range []string{"b", "a"} {
		doc := fmt.Sprintf(`{"sites":[{"key":"same","name":"片库","type":1,"api":"https://%s.example/api"},{"type":1,"api":"https://disabled.example/api","searchable":0}],"parses":[{"type":1,"url":"https://parse-%s.example/p"}]}`, name, name)
		if _, err := p.importText(ctx, doc, name); err != nil {
			t.Fatal(err)
		}
	}
	st := tvbox.NewStore(p.dir).LoadState()
	original := st.ActiveSubID
	st.Subscriptions = append(st.Subscriptions, tvbox.Subscription{ID: "broken", URL: "https://broken.example/config"})
	res, err := p.search(ctx, st, title)
	if err != nil || res.completed != 2 || res.failed != 1 || len(res.groups) != 3 || len(res.groups[0].items) != 2 {
		t.Fatal(err, res)
	}
	hits := res.hits(res.groups[0])
	if hits[0].item.Title != title || hits[0].item.Year != "2026" || hits[0].source.sel.sub.Name != "a" || hits[1].source.sel.sub.Name != "b" {
		t.Fatal(hits)
	}
	film, err := p.film(ctx, hits[0])
	if err != nil {
		t.Fatal(err)
	}
	manual := (&vodManager{profile: p}).otherLines(ctx, st, vodCursor{film, 0, 1})
	if len(manual) != 2 || manual[0].line().Flag != "B" || manual[1].line().Flag != "C" || manual[1].episode().Name != "02" {
		t.Fatal("manual picker did not preserve episode", manual)
	}
	for _, fromSearch := range []bool{true, false} {
		film.alternatives = nil
		if fromSearch {
			film.alternatives = hits
		}
		recovery := newVODRecovery(st, film, "A", film.detail.Routes[0].Episodes[1], true)
		for _, want := range []string{"2", "backup", "replacement"} {
			v, err := recovery.next(ctx, p, "https://site.example")
			if err != nil || v.media != "https://cdn.example/"+want+".mp4" {
				t.Fatal(fromSearch, want, v, err)
			}
		}
		if _, err := recovery.next(ctx, p, "https://site.example"); !errors.Is(err, errVODExhausted) {
			t.Fatal(err)
		}
	}
	if got := tvbox.NewStore(p.dir).LoadState(); got.ActiveSubID != original || got.ActiveSiteKey != "" || len(got.Subscriptions) != 2 {
		t.Fatal(got)
	}
	// Exercise the actual result and provider controls, including navigating back.
	m := vodManager{task: mobileTask{busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	var opened string
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			m.resultCards(res.groups, res, func(hit vodHit, all []vodHit) {
				opened = hit.source.sel.sub.Name
				if len(all) != 2 {
					t.Error(all)
				}
			})
		})
	}, 390, 844)
	defer tt.Close()
	for _, label := range []string{"星河", "b · 片库  2026", "返回搜索结果"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Advance(time.Second)
	}
	if opened != "b" || !tt.HasText("2026 · 2 个片源") {
		t.Fatal(opened)
	}
}

func TestVODParserFailover(t *testing.T) {
	var calls []string
	p := testVOD(t, func(r *http.Request) string {
		calls = append(calls, r.URL.Path)
		if r.URL.Query().Get("url") != "token_1" || r.Header.Get("Cookie") != "" {
			t.Error(r.URL, r.Header)
		}
		switch r.URL.Path {
		case "/invalid":
			return "not JSON"
		case "/nested":
			return `{"data":{"url":"https://cdn.example/bad.mp4","jx":1}}`
		case "/private":
			return `{"url":"https://127.0.0.1/secret.mp4"}`
		case "/qualities":
			return `{"url":["HD","https://cdn.example/a.mp4","SD","https://cdn.example/b.mp4"],"header":{"Referer":"https://first.example/"}}`
		case "/fallback":
			return `{"url":["https://cdn.example/a.mp4","https://cdn.example/c.mp4"],"header":{"Origin":"https://last.example"}}`
		}
		t.Error(r.URL)
		return ""
	})
	sel := openVODFixture(t, p, `{"sites":[{"type":1,"api":"https://cms.example/api","playUrl":"json:https://p.example/invalid?url="}],"parses":[{"type":1,"url":"https://p.example/ignore","ext":{"flag":["other"]}},{"type":1,"url":"https://p.example/invalid"},{"type":1,"url":"https://p.example/nested"},{"type":1,"url":"https://p.example/private"},{"type":1,"url":"https://p.example/qualities"},{"type":1,"url":"https://p.example/fallback"}]}`)
	ctx := t.Context()
	resolver, err := p.episodeResolver(ctx, sel.cfg, vodPage{site: sel.cfg.Sites[0]}, "id", "line", tvbox.Episode{URL: "token_1"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, want := range []string{"a", "b", "c"} {
		v, err := resolver.next(ctx, p, "https://site.example", seen)
		if err != nil || v.media != "https://cdn.example/"+want+".mp4" {
			t.Fatal(want, err, v)
		}
		if want != "c" && len(calls) != 4 || want == "c" && (v.headers["Referer"] != "" || v.headers["Origin"] == "") {
			t.Fatal(calls, v.headers)
		}
	}
	if _, err = resolver.next(ctx, p, "https://site.example", seen); !errors.Is(err, errVODParse) || !slices.Equal(calls, []string{"/invalid", "/nested", "/private", "/qualities", "/fallback"}) {
		t.Fatal(calls, err)
	}
}

func TestVODRecoveryGuards(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string { t.Error(r.URL); return "" })
	main := tvbox.Episode{Name: "第1集", URL: "bad"}
	backup := tvbox.Episode{Name: "01", URL: "https://cdn.example/1.mp4"}
	for _, tc := range []struct {
		name                     string
		auto, generated, dup, ok bool
	}{
		{name: "resolution failure", auto: true, ok: true}, {name: "disabled"}, {name: "generated", auto: true, generated: true}, {name: "duplicate", auto: true, dup: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			primary := main
			primary.GeneratedName = tc.generated
			eps := []tvbox.Episode{backup}
			if tc.dup {
				eps = append(eps, backup)
			}
			film := &vodFilm{hit: vodHit{source: vodSource{sel: &vodSelection{cfg: &tvbox.LoadedConfig{}}, page: vodPage{site: tvbox.Site{Type: tvbox.SiteCMSJSON}}}}, detail: &tvbox.VodDetail{Routes: []tvbox.PlayRoute{{Flag: "a", Episodes: []tvbox.Episode{primary}}, {Flag: "b", Episodes: eps}}}}
			r := newVODRecovery(tvbox.State{}, film, "a", primary, tc.auto)
			v, err := r.next(t.Context(), p, "https://site.example")
			if tc.ok != (err == nil) || tc.ok && v.media != backup.URL {
				t.Fatal(v, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.search(ctx, tvbox.State{}, "电影"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := p.search(t.Context(), tvbox.State{}, strings.Repeat(" ", 10)); err == nil {
		t.Fatal("empty search")
	}
}

func TestVODSearchActiveDepotAndLimits(t *testing.T) {
	var sites []string
	for i := range 25 {
		sites = append(sites, fmt.Sprintf(`{"key":"s%d","api":"https://cms.example/%d","type":1}`, i, i))
	}
	p := testVOD(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/root":
			return `{"urls":[{"url":"./unused"},{"url":"./chosen"}]}`
		case "/chosen":
			return `{"sites":[` + strings.Join(sites, ",") + `]}`
		case "/unused", "/23":
			t.Error("ignored active depot or site", r.URL)
		}
		if r.URL.Query().Get("wd") != "星河" {
			t.Error(r.URL)
		}
		return `{"list":[{"vod_id":"1","vod_name":"星河"}]}`
	})
	st := tvbox.State{ActiveSubID: "a", ActiveSiteKey: "s24", ActiveDepotURL: "https://lists.example/chosen", Subscriptions: []tvbox.Subscription{{ID: "a", URL: "https://lists.example/root"}}}
	r, err := p.search(t.Context(), st, "星河")
	if err != nil || r.completed != 24 || r.skipped != 1 || len(r.groups) != 1 || len(r.groups[0].items) != 24 {
		t.Fatal(r, err)
	}
	if first := r.hits(r.groups[0])[0]; first.source.page.site.Key != "s24" || first.source.sel.cfg.ActiveDepot != st.ActiveDepotURL {
		t.Fatal(first)
	}
}

func TestVODRecoveryRejectsDifferentFilm(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string {
		if r.URL.Query().Get("ids") != "detail-conflict" {
			t.Error("wrong title/year reached detail", r.URL)
		}
		return `{"list":[{"vod_id":"detail-conflict","vod_name":"星河","vod_year":"2025","vod_play_from":"a","vod_play_url":"正片$https://cdn.example/wrong.mp4"}]}`
	})
	hit := func(id, title, year string) vodHit {
		src := vodSource{sel: &vodSelection{sub: tvbox.Subscription{ID: id}, cfg: &tvbox.LoadedConfig{}}, page: vodPage{site: tvbox.Site{Key: "same", Type: tvbox.SiteCMSJSON, API: "https://cms.example/vod", Changeable: 1}}}
		return vodHit{source: src, item: searchResult{ID: id, Title: title, Year: year}}
	}
	ep := tvbox.Episode{Name: "正片", URL: "unavailable"}
	film := &vodFilm{hit: hit("original", "星河", "2026"), detail: &tvbox.VodDetail{Routes: []tvbox.PlayRoute{{Flag: "a", Episodes: []tvbox.Episode{ep}}}}, alternatives: []vodHit{hit("wrong-year", "星河", "2020"), hit("wrong-season", "星河 第二季", "2026"), hit("detail-conflict", "星河", "2026")}}
	r := newVODRecovery(tvbox.State{}, film, "a", ep, true)
	if v, err := r.next(t.Context(), p, "https://site.example"); err == nil || v != nil || r.attempts != 1 {
		t.Fatal(v, err, r.attempts)
	}
}
