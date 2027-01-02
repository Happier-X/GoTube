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

func TestVODRecoveryRouteRotation(t *testing.T) {
	d := watchFilm()
	var routes []tvbox.PlayRoute
	for i, flag := range []string{"首条m3u8", "夸克原画#1", "普通", "夸克智#1", "115直连", "其他转码", "115转码", "末条"} {
		routes = append(routes, tvbox.PlayRoute{Flag: flag, Episodes: []tvbox.Episode{{Name: "EP02", URL: fmt.Sprintf("https://cdn.example/%d.mp4", i)}}})
	}
	// Repeated provider request and a different route resolving to an already
	// played URL must not consume another playback attempt.
	routes = append(routes, routes[4], tvbox.PlayRoute{Flag: "重复地址", Episodes: routes[7].Episodes})
	d.detail.Routes = routes
	p := testVOD(t, func(req *http.Request) string { t.Fatal(req.URL); return "" })
	for range 2 { // explicit reselection resets all attempts
		r := newVODRecovery(tvbox.State{}, d, routes[1].Flag, routes[1].Episodes[0], true)
		if len(r.lines) != 8 {
			t.Fatal(r.lines)
		}
		for _, i := range []int{1, 3, 4, 6, 7, 0, 2} {
			v, err := r.next(t.Context(), p, "https://site.example")
			if err != nil || r.current.flag != routes[i].Flag || v.media != routes[i].Episodes[0].URL {
				t.Fatal(i, err, r.current, v)
			}
		}
		if _, err := r.next(t.Context(), p, "https://site.example"); !errors.Is(err, errVODExhausted) {
			t.Fatal(err)
		}
	}
	d.detail.Routes = make([]tvbox.PlayRoute, 21)
	for i := range d.detail.Routes {
		d.detail.Routes[i] = tvbox.PlayRoute{Flag: fmt.Sprint(i), Episodes: routes[0].Episodes}
	}
	r := newVODRecovery(tvbox.State{}, d, "19", routes[0].Episodes[0], true)
	if len(r.lines) != len(d.detail.Routes) {
		t.Fatal(len(r.lines))
	}
	for i, line := range r.lines {
		if line.flag != fmt.Sprint((19+i)%len(d.detail.Routes)) {
			t.Fatal(i, line.flag)
		}
	}
}

func TestVODRecoveryRejectsAmbiguousTranscodes(t *testing.T) {
	d := watchFilm()
	c := vodCursor{d, 0, 1}
	d.detail.Routes[0].Flag = "原画 / 直链#2"
	for _, labels := range [][]string{
		{"第2集", "第02集"}, {"EP02.mkv", "02"}, {"S01E02", "S02E02"},
		{"第2集【预告】"}, {"第2集【上】"}, {"EP02-03.mp4"}, {"星河.S01E02.Trailer.mkv"},
	} {
		line := tvbox.PlayRoute{Flag: "夸克智#2"}
		for i, name := range labels {
			line.Episodes = append(line.Episodes, tvbox.Episode{Name: name, URL: fmt.Sprint(i)})
		}
		d.detail.Routes[1] = line
		if r := newVODRecovery(tvbox.State{}, d, c.line().Flag, c.episode(), false); len(r.lines) != 1 {
			t.Fatal("unsafe transcode", labels)
		}
	}
	d.detail.Routes[1] = tvbox.PlayRoute{Flag: "夸克智#2", Episodes: []tvbox.Episode{{Name: "EP02", URL: "one"}}}
	d.detail.Routes = append(d.detail.Routes, tvbox.PlayRoute{Flag: "UC转码#2", Episodes: []tvbox.Episode{{Name: "EP02", URL: "two"}}})
	if r := newVODRecovery(tvbox.State{}, d, c.line().Flag, c.episode(), true); len(r.lines) != 1 {
		t.Fatal("bare original had two possible providers", r.lines)
	}
	d.detail.Routes[2].Flag = "UC转码#3"
	if r := newVODRecovery(tvbox.State{}, d, c.line().Flag, c.episode(), false); len(r.lines) != 2 || r.lines[1].ep.URL != "one" {
		t.Fatal("unique same-group transcode missing", r.lines)
	}
}

func TestVODRecoveryBackupRotationAndLimit(t *testing.T) {
	d := watchFilm()
	d.hit.item.Year = "2026"
	d.hit.source.page.site.Changeable = 1
	hit := func(site string) vodHit {
		h := d.hit
		h.source.page.site.Key, h.item.ID = site, site
		return h
	}
	disabled := hit("disabled")
	disabled.source.page.site.Changeable = 0
	d.alternatives = []vodHit{hit("a"), hit("b"), hit("overflow"), d.hit, disabled, hit("c"), hit("c")}
	var calls []string
	p := testVOD(t, func(req *http.Request) string {
		id := req.URL.Query().Get("ids")
		calls = append(calls, id)
		switch id {
		case "a":
			return "invalid"
		case "c":
			return `{"list":[{"vod_id":"c","vod_name":"星河","vod_year":"2026","vod_play_from":"错集","vod_play_url":"第3集$https://cdn.example/wrong.mp4"}]}`
		case "b":
			return `{"list":[{"vod_id":"b","vod_name":"星河","vod_year":"2026","vod_play_from":"first$$$m3u8$$$last","vod_play_url":"02$https://cdn.example/first.mp4$$$EP02$https://cdn.example/default.m3u8#EP01$https://cdn.example/wrong.mp4$$$第2集$https://cdn.example/last.mp4"}]}`
		}
		t.Fatal(req.URL)
		return ""
	})
	c := vodCursor{d, 0, 1}
	r := newVODRecovery(tvbox.State{}, d, c.line().Flag, c.episode(), true)
	for _, want := range []string{c.episode().URL, "https://cdn.example/default.m3u8", "https://cdn.example/last.mp4", "https://cdn.example/first.mp4"} {
		v, err := r.next(t.Context(), p, "https://site.example")
		if err != nil || v.media != want || c.playing(r.current) != c {
			t.Fatal(err, v, r.current)
		}
	}
	if _, err := r.next(t.Context(), p, "https://site.example"); !errors.Is(err, errVODExhausted) || !slices.Equal(calls, []string{"c", "a", "b"}) || r.attempts != 3 {
		t.Fatal(err, calls, r.attempts)
	}
}

func TestVODRecoveryStageAndDisabledSwitch(t *testing.T) {
	p := offlineFixture(t, func(req *http.Request) string { t.Fatal(req.URL); return "" })
	d := watchFilm()
	d.hit.item.Year = "2026"
	d.hit.source.page.site.Changeable = 1
	c := vodCursor{d, 0, 1}
	d.detail.Routes[0].Flag = "夸克原画#2"
	backup := tvbox.Episode{Name: "EP02.mkv", URL: "https://cdn.example/transcoded.mp4"}
	d.detail.Routes = append(d.detail.Routes, tvbox.PlayRoute{Flag: "夸克智#2", Episodes: []tvbox.Episode{backup, c.line().Episodes[0]}})
	stage := p.stageVOD(t.Context(), c, "HD")
	if stage == nil || len(stage.session.lines) != 0 || stage.session.search {
		t.Fatal(stage)
	}
	r := stage.activate(tvbox.State{}, false)
	r.resolver.reply.urls = []string{"https://cdn.example/original-again.mp4"}
	v, err := r.next(t.Context(), p, p.api.base)
	if err != nil || v.media != backup.URL || r.preferred != "HD" || r.search || r.auto || len(r.seen) != 2 {
		t.Fatal(v, err, r)
	}
	if _, err := r.next(t.Context(), p, p.api.base); !errors.Is(err, errVODExhausted) || newVODDriveRetry(c, 42, err) == nil {
		t.Fatal("login retry lost", err)
	}
	// An unresolvable primary must not cause speculative background requests.
	c.line().Episodes[1].URL = "invalid"
	if p.stageVOD(t.Context(), c, "") != nil {
		t.Fatal("staged a transcode before activation")
	}
	r = newVODRecovery(tvbox.State{}, d, c.line().Flag, c.episode(), false)
	if v, err := r.next(t.Context(), p, p.api.base); err != nil || v.media != backup.URL {
		t.Fatal("no transcode after primary parse failure", v, err)
	}
}

func TestVODRecoveryPosition(t *testing.T) {
	const at = 4*time.Minute + 123*time.Millisecond
	controls := androidPlayback{quality: &episodeQuality{position: at}}
	old := controls.vodRecoveryHooks(func(string, bool) { t.Fatal("stale callback") })
	if to, manual := controls.initialSeek(240, 0, time.Hour); manual || to != at || controls.vodRetryPosition() != at {
		t.Fatal(to, manual)
	}
	for _, target := range []time.Duration{6*time.Minute + 123*time.Millisecond, 0} {
		old.requestManualSeek(target, time.Hour)
		hook := controls.vodRecoveryHooks(func(string, bool) {})
		hook.fail("", true)
		if to, manual := controls.initialSeek(240, time.Minute, time.Hour); !manual || to != target || controls.vodRetryPosition() != target || hook == old {
			t.Fatal(to, manual, controls.vodRetryPosition())
		}
		hook.pendingSeek = nil
		controls.rememberProgress(240, videoState{Ready: true, PositionMS: target.Milliseconds()})
		if controls.vodRetryPosition() != target {
			t.Fatal("lost confirmed progress")
		}
		old = hook
	}
}

func TestEmptyFilmSearchesSubscription(t *testing.T) {
	original := watchFilm()
	original.hit.item = searchResult{Title: "心诉", ID: "1", Year: "2026"}
	original.detail.Routes = nil
	original.alternatives = nil
	st := tvbox.State{Subscriptions: []tvbox.Subscription{original.hit.source.sel.sub}}
	p := testVOD(t, func(r *http.Request) string {
		switch {
		case r.URL.Host == "lists.example":
			return `{"sites":[{"key":"backup","name":"备用","type":1,"api":"https://cms.example/backup"}]}`
		case r.URL.Query().Get("wd") == "心诉":
			return `{"list":[{"vod_id":"b","vod_name":"心诉","vod_year":"2026"}]}`
		case r.URL.Query().Get("ids") == "b":
			return `{"list":[{"vod_id":"b","vod_name":"心诉","vod_play_from":"备用","vod_play_url":"第1集$https://cdn.example/1.mp4#第2集$https://cdn.example/2.mp4"}]}`
		}
		t.Error(r.URL)
		return ""
	})
	next, err := p.findPlayableFilm(t.Context(), st, original)
	if err != nil || next.hit.item.ID != "b" || !next.hasEpisodes() {
		t.Fatal(next, err)
	}
	cursor := vodCursor{next, tvbox.PickDefaultRoute(next.detail.Routes, ""), 1}
	if cursor.episode().Name != "第2集" || cursor.episode().URL != "https://cdn.example/2.mp4" {
		t.Fatal(cursor.episode())
	}
}

func TestEmptyFilmFindsEpisodes(t *testing.T) {
	original := watchFilm()
	original.hit.item = searchResult{Title: "心诉", Year: "2026", ID: "7"}
	original.detail.Routes = []tvbox.PlayRoute{{Flag: "空线路"}}
	st := tvbox.State{Subscriptions: []tvbox.Subscription{original.hit.source.sel.sub}}
	original.alternatives = []vodHit{original.hit}
	for _, id := range []string{"8", "9", "10"} {
		h := original.hit
		h.item.ID = id
		h.source.page.site.Key = id
		original.alternatives = append(original.alternatives, h)
	}
	p := testVOD(t, func(r *http.Request) string {
		switch r.URL.Query().Get("ids") {
		case "8":
			return `{"list":[{"vod_id":"8","vod_name":"心诉","vod_year":"2025","vod_play_url":"第1集$https://cdn.example/wrong.mp4"}]}`
		case "9":
			return `{"list":[{"vod_id":"9","vod_name":"心诉"}]}`
		case "10":
			return `{"list":[{"vod_id":"10","vod_name":"心诉","vod_year":"2026","vod_play_from":"正片","vod_play_url":"第1集$https://cdn.example/1.mp4"}]}`
		}
		t.Error(r.URL)
		return ""
	})
	next, err := p.findPlayableFilm(t.Context(), st, original)
	if err != nil || next.hit.item.ID != "10" || !next.hasEpisodes() || original.hasEpisodes() {
		t.Fatal(next, err)
	}
	original.alternatives = original.alternatives[:3]
	if _, err := p.findPlayableFilm(t.Context(), st, original); err == nil {
		t.Fatal("accepted empty or unrelated film")
	}
}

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
	for i := range vodSearchSites + 1 {
		sites = append(sites, fmt.Sprintf(`{"key":"s%d","api":"https://cms.example/%d","type":1}`, i, i))
	}
	p := testVOD(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/root":
			return `{"urls":[{"url":"./unused"},{"url":"./chosen"}]}`
		case "/chosen":
			return `{"sites":[` + strings.Join(sites, ",") + `]}`
		case "/unused", fmt.Sprintf("/%d", vodSearchSites-1):
			t.Error("ignored active depot or site", r.URL)
		}
		if r.URL.Query().Get("wd") != "星河" {
			t.Error(r.URL)
		}
		return `{"list":[{"vod_id":"1","vod_name":"星河"}]}`
	})
	st := tvbox.State{ActiveSubID: "a", ActiveSiteKey: fmt.Sprintf("s%d", vodSearchSites), ActiveDepotURL: "https://lists.example/chosen", Subscriptions: []tvbox.Subscription{{ID: "a", URL: "https://lists.example/root"}}}
	r, err := p.search(t.Context(), st, "星河")
	if err != nil || r.completed != vodSearchSites || r.skipped != 1 || len(r.groups) != 1 || len(r.groups[0].items) != vodSearchSites {
		t.Fatal(r, err)
	}
	if first := r.hits(r.groups[0])[0]; first.source.page.site.Key != st.ActiveSiteKey || first.source.sel.cfg.ActiveDepot != st.ActiveDepotURL {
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
