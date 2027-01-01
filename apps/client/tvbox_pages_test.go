package main

import (
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODPageNavigation(t *testing.T) {
	d := watchFilm()
	st := tvbox.State{Subscriptions: []tvbox.Subscription{d.hit.source.sel.sub}}
	if !d.hit.available(st) || activeVODHits(st, nil) != nil {
		t.Fatal("missing subscription or changed automatic search policy")
	}
	st.Subscriptions[0].URL = "https://lists.example/replaced"
	if d.hit.available(st) || len(activeVODHits(st, []vodHit{d.hit})) != 0 {
		t.Fatal("stale source after subscription edit")
	}
	d.hit.item.ID = "opaque?token=private"
	a := &app{router: ui.NewRouter("/search"), api: newAPIClient("https://site.example", ""), query: ui.NewSignal("站点查询")}
	a.openLocalFilm(d.hit, nil)
	if a.router.Path() != "/detail/local/1/vod" || a.vodNav.find("1").hit.item.ID != d.hit.item.ID {
		t.Fatal(a.router.Path())
	}
	a.playLocal(vodCursor{d, 1, 1}, 17*time.Second)
	if e := a.vodNav.find("2"); a.router.Path() != "/play/local/2/vod/start" || e.cursor.episode().Name != "第2集" || e.at != 17*time.Second {
		t.Fatal(a.router.Path(), e)
	}
	a.router.Back()
	if a.router.Path() != "/detail/local/1/vod" {
		t.Fatal(a.router.Path())
	}
	a.router.Back()
	if a.router.Path() != "/search" {
		t.Fatal(a.router.Path())
	}
	a.openLocalSearch("本机关键词")
	if a.router.Query("local") != "3" || a.vodNav.find("3").query != "本机关键词" || a.query.Peek() != "站点查询" {
		t.Fatal("local search crossed scopes")
	}
	ref := watchFilm().bookmark()
	a.openLocalRecord(ref, true, false)
	if a.router.Path() != "/play/local/4/vod/start" || a.vodNav.find("4").saved != ref {
		t.Fatal("history did not resume")
	}
	a.openLocalRecord(ref, false, true)
	if a.router.Path() != "/detail/local/5/vod" || !a.vodNav.find("5").follow {
		t.Fatal("follow did not open details")
	}
	for range 16 {
		a.vodNav.push(vodPageEntry{})
	}
	if a.vodNav.find("1") != nil || len(a.vodNav.entries) > 16 {
		t.Fatal("expired page retained")
	}
}
func TestVODPageSearchFilters(t *testing.T) {
	d := watchFilm()
	a := &app{aggregateSearch: ui.NewSignal(true), exactSearch: ui.NewSignal(false), store: &deviceStore{dir: t.TempDir()}, notice: ui.NewSignal("")}
	first := d.hit.item
	first.Year = "2026"
	first.Source = "0"
	first.SourceName = "主站"
	second := first
	second.Source = "1"
	second.SourceName = "备站"
	results := ui.NewSignalFunc([]searchResult{first, second}, nil)
	r := &vodSearchResult{sources: map[string]vodSource{"0": d.hit.source, "1": d.hit.source}}
	var selected string
	m := vodManager{}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			a.resultPanel(ui.NewSignal("星河"), results, ui.NewSignal(false), ui.NewSignal(true), func() {}, func(groups []searchGroup) {
				m.resultCards(groups, r, func(h vodHit, hits []vodHit) {
					selected = h.item.SourceName
					if len(hits) != 2 || h.source.sel != d.hit.source.sel {
						t.Error("lost original subscription")
					}
				})
			})
		})
	}, 390, 844)
	defer tt.Close()
	for _, label := range []string{"星河", "备站  2026", "返回搜索结果", "筛选", "聚合 · 开"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, tt.Texts(), err)
		}
		tt.Advance(time.Second)
	}
	if selected != "备站" || !tt.HasText("2026 · 主站") || !tt.HasText("2026 · 备站") {
		t.Fatal(selected, tt.Texts())
	}
}
func TestVODPageWatchFilter(t *testing.T) {
	d := watchFilm()
	h := (vodCursor{d, 0, 1}).checkpoint("高清")
	h.Position = 10 * time.Second
	h.Duration = time.Minute
	store := tvbox.NewStore("")
	if err := store.SaveHistory(h); err != nil {
		t.Fatal(err)
	}
	filter := ui.NewSignal("")
	m := vodManager{watch: store, revision: ui.NewSignal(0), task: mobileTask{a: &app{}, busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() { m.watchRows(vodHistory, filter, func(tvbox.FavoriteEntry, bool) {}) })
	}, 320, 700)
	defer tt.Close()
	if !tt.HasText("清空观看历史") {
		t.Fatal(tt.Texts())
	}
	filter.Set("片源")
	tt.Advance(time.Second)
	if tt.HasText("清空观看历史") || !tt.HasText("查看选集") {
		t.Fatal(tt.Texts())
	}
	filter.Set("未命中")
	tt.Advance(time.Second)
	if !tt.HasText("没有匹配的内容") || len(store.History()) != 1 {
		t.Fatal(tt.Texts())
	}
}
func TestEmptyFilmActions(t *testing.T) {
	for _, year := range []string{"", "2026"} {
		d := watchFilm()
		d.hit.item = searchResult{Title: "心诉", Year: year}
		d.detail.Routes = nil
		word, tried := "", false
		tt := newTestUI(t, func() {
			ui.Column().Children(func() {
				emptyFilmActions(d, ui.NewSignal(false), func() { tried = true }, func(q string) { word = q })
			})
		}, 320, 640)
		tt.Advance(time.Second)
		if year == "" && tt.HasText("查找其他片源的分集") {
			t.Fatal("unverified title")
		}
		if year != "" && (tt.Click("查找其他片源的分集") != nil || !tried) {
			t.Fatal(tt.Texts())
		}
		if tt.Click("按片名手动选源") != nil || word != "心诉" {
			t.Fatal(tt.Texts())
		}
		tt.Close()
	}
}

func TestVODPagePicker(t *testing.T) {
	d := watchFilm()
	c := vodCursor{d, 0, 1}
	backup := &d.detail.Routes[1]
	backup.Episodes = []tvbox.Episode{{Name: "预告"}, {Name: "第3集"}, {Name: "第02集", URL: "https://cdn.example/b.mp4"}}
	options := c.matchingLines(d)
	if len(options) != 1 || options[0].index != 2 || options[0].route != 1 {
		t.Fatal(options)
	}
	backup.Episodes = append(backup.Episodes, tvbox.Episode{Name: "第2集", URL: "https://cdn.example/c.mp4"})
	if len(c.matchingLines(d)) != 0 {
		t.Fatal("accepted ambiguous episode")
	}
	item := localEpisodeData(d.detail.Vod, c.line())
	if item.ID != "" || item.Source != "" || strings.Join(item.Episodes, "") != "" || episodeLabel(&item, 1) != "第2集" {
		t.Fatal(item)
	}
	m := vodManager{task: mobileTask{a: &app{}, ctx: t.Context(), busy: ui.NewSignal(false)}}
	var picked vodCursor
	var view *vodPicker
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			chrome := libraryChrome("星河")
			view = m.playerPicker(c, vodLine{source: d.hit.source, flag: c.line().Flag}, &chrome, func(n vodCursor, _ time.Duration) { picked = n })
			ui.Button("选集 / 换源").OnClick(func() { view.show(false) })
			view.render(&m, d.bookmark(), func() {}, func() {})
		})
	}, 820, 640)
	defer tt.Close()
	if err := tt.Click("选集 / 换源"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if !tt.HasText("换源") || !view.open.Peek() {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("第3集"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Advance(time.Second)
	if picked.index != 2 || view.open.Peek() {
		t.Fatal(picked, tt.Texts())
	}
}
