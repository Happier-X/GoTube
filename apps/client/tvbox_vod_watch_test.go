package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func watchFilm() *vodFilm {
	sel := &vodSelection{sub: tvbox.Subscription{ID: "one", Name: "订阅", URL: "https://lists.example/a"}, cfg: &tvbox.LoadedConfig{ActiveDepot: "https://lists.example/b"}}
	src := vodSource{sel: sel, page: vodPage{site: tvbox.Site{Key: "demo", Name: "片源", API: "https://cms.example/api", Type: tvbox.SiteCMSJSON}}}
	eps := []tvbox.Episode{{Name: "第1集", URL: "https://cdn.example/1.mp4?sig=private"}, {Name: "第2集", Index: 1, URL: "https://cdn.example/2.mp4?sig=private"}, {Name: "第3集", Index: 2, URL: "https://cdn.example/3.mp4?sig=private"}}
	return &vodFilm{hit: vodHit{source: src, item: searchResult{ID: "7", Title: "星河"}}, detail: &tvbox.VodDetail{Vod: tvbox.Vod{ID: "7", Title: "星河"}, Routes: []tvbox.PlayRoute{{Flag: "主线", Episodes: eps}, {Flag: "备用", Episodes: slices.Clone(eps)}}}}
}

func TestVODWatchPersistence(t *testing.T) {
	d := watchFilm()
	ref := d.bookmark()
	dir := t.TempDir()
	var cache vodWatchCache
	store := cache.open(dir)
	if on, err := store.ToggleFavorite(ref); err != nil || !on {
		t.Fatal(err)
	}
	now := time.Now()
	c := vodCursor{d, 1, 1}
	r := vodRecorder{store: store, entry: c.checkpoint("1080P")}
	if r.record(videoState{Live: true, Ready: true, PositionMS: 2}, now) || r.record(videoState{PositionMS: 234}, now) || len(store.History()) != 0 {
		t.Fatal("recorded invalid tick")
	}
	v := videoState{Ready: true, PositionMS: 12345, DurationMS: 90000}
	if !r.record(v, now) {
		t.Fatal("first progress")
	}
	v.PositionMS = 13200
	if r.record(v, now.Add(time.Second)) || !r.record(v, now.Add(5*time.Second)) {
		t.Fatal("checkpoint interval")
	}
	v.PositionMS = 42400
	v.Checkpoint = true
	if !r.record(v, now.Add(6*time.Second)) || r.record(v, now.Add(6*time.Second)) {
		t.Fatal("checkpoint deduplication")
	}
	if cache.open(dir) != store || len(store.History()) != 1 {
		t.Fatal("immediate reopen lost progress")
	}
	if err := store.FlushHistory(); err != nil {
		t.Fatal(err)
	}
	other := cache.open(t.TempDir())
	if len(other.History()) != 0 || len(other.Favorites()) != 0 {
		t.Fatal("cross-profile leak")
	}
	fresh := cache.open(dir)
	h, ok := fresh.LookupHistory(ref.SiteKey, ref.VodID)
	if !ok || h.Position != 42400*time.Millisecond || h.Duration != 90*time.Second || h.EpisodeIdx != 1 || h.Quality != "1080P" || h.RouteFlag != "备用" || !fresh.IsFavorite(ref.SiteKey, ref.VodID) {
		t.Fatal(h)
	}
	for _, file := range []string{"tvbox-history.json", "tvbox-favorites.json"} {
		raw, err := os.ReadFile(filepath.Join(dir, "watch", file))
		if err != nil || strings.Contains(string(raw), "cdn.example") || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "cms.example") {
			t.Fatal(file, err)
		}
	}
	d.hit.source.sel.sub.ID = "two"
	if fresh.IsFavorite(d.bookmark().SiteKey, "7") {
		t.Fatal("other subscription")
	}
	d.hit.source.sel.sub.ID = "one"
	d.hit.source.sel.cfg.ActiveDepot = "https://lists.example/c"
	if _, ok := fresh.LookupHistory(d.bookmark().SiteKey, "7"); ok {
		t.Fatal("other depot")
	}
	if err := fresh.RemoveHistory(h.SiteKey, h.VodID); err != nil || len(fresh.History()) != 0 || len(fresh.Favorites()) != 1 {
		t.Fatal(err)
	}
	if on, err := fresh.ToggleFavorite(ref); err != nil || on {
		t.Fatal(err)
	}
	if err := fresh.SaveHistory(h); err != nil {
		t.Fatal(err)
	}
	if err := fresh.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	after := tvbox.NewStore(filepath.Join(dir, "watch"))
	if len(after.Favorites()) != 0 || len(after.History()) != 0 {
		t.Fatal("removed item restored")
	}
	for _, id := range []string{"", "https://pan.quark.cn/s/demo?pwd=private", "x?token=private", "{data}", "id\n"} {
		if watchID(id) {
			t.Fatal("temporary identifier")
		}
	}
}

func TestVODWatchConcurrentFlush(t *testing.T) {
	dir := t.TempDir()
	var cache vodWatchCache
	s := cache.open(dir)
	entry := (vodCursor{watchFilm(), 0, 0}).checkpoint("原画")
	var group sync.WaitGroup
	for i := range 12 {
		entry.Position = time.Duration(i+1) * time.Second
		if err := s.SaveHistory(entry); err != nil {
			t.Fatal(err)
		}
		group.Go(func() {
			if cache.open(dir) != s {
				t.Error("page reopened with stale store")
			}
			if err := s.FlushHistory(); err != nil {
				t.Error(err)
			}
			if rows := s.History(); len(rows) > 1 {
				t.Error("duplicate progress entries")
			}
		})
	}
	if err := s.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	group.Wait()
	if rows := tvbox.NewStore(filepath.Join(dir, "watch")).History(); len(rows) != 0 {
		t.Fatal("late flush restored deleted progress", rows)
	}
}

func TestVODWatchRestoreAndNext(t *testing.T) {
	d := watchFilm()
	c := vodCursor{d, 1, 1}
	h := c.checkpoint("原画")
	h.Position = 44 * time.Second
	h.Duration = time.Minute
	got, ok := restoreVOD(d, h)
	if !ok || got != c {
		t.Fatal(got)
	}
	if next, at := got.continuation(h); next != c || at != 44*time.Second {
		t.Fatal(next, at)
	}
	h.Position = h.Duration - time.Second
	if next, at := got.continuation(h); next.index != 2 || next.route != 1 || at != 0 {
		t.Fatal(next, at)
	}
	last := vodCursor{d, 1, 2}
	if _, ok := last.step(1); ok {
		t.Fatal("past final episode")
	}
	if target, at := last.continuation(h); target != last || at != 0 {
		t.Fatal("replay last")
	}
	if prev, ok := last.step(-1); !ok || prev != c {
		t.Fatal("previous")
	}
	var recorder vodRecorder
	end := videoState{Ready: true, Ended: true}
	if !recorder.advance(end, true, true) || recorder.advance(end, true, true) {
		t.Fatal("duplicate completion")
	}
	if recorder.advance(videoState{Ready: true}, true, true) || recorder.advance(end, false, true) {
		t.Fatal("disabled auto next")
	}
	recorder.advance(videoState{Ready: true}, true, true)
	if recorder.advance(end, true, false) {
		t.Fatal("last episode")
	}
	d.detail.Routes[1].Episodes[1].URL = "https://cdn.example/fresh.mp4"
	d.detail.Routes[1].Episodes = append([]tvbox.Episode{{Name: "预告", URL: "trailer"}}, d.detail.Routes[1].Episodes...)
	if target, ok := restoreVOD(d, h); !ok || target.index != 2 || target.route != 1 {
		t.Fatal("reordered episode", target)
	}
	d.detail.Routes = d.detail.Routes[:1]
	if target, ok := restoreVOD(d, h); !ok || target.index != 1 || target.route != 0 {
		t.Fatal("removed route", target)
	}
	d.detail.Routes[0].Episodes = append(d.detail.Routes[0].Episodes, tvbox.Episode{Name: "02", URL: "duplicate"})
	if _, ok := restoreVOD(d, h); ok {
		t.Fatal("ambiguous episode")
	}
	d.detail.Routes[0].Episodes[0].GeneratedName = true
	h = (vodCursor{d, 0, 0}).checkpoint("")
	if _, ok := restoreVOD(d, h); !ok {
		t.Fatal("exact unnamed episode")
	}
	d.detail.Routes[0].Episodes[0].URL = "changed"
	if _, ok := restoreVOD(d, h); ok {
		t.Fatal("guessed unnamed episode")
	}
	d.detail.Routes = nil
	if _, ok := restoreVOD(d, h); ok {
		t.Fatal("empty detail")
	}
}

func TestVODWatchFallbackAndQuality(t *testing.T) {
	d := watchFilm()
	c := vodCursor{d, 0, 1}
	line := vodLine{source: d.hit.source, flag: "备用", ep: d.detail.Routes[1].Episodes[1]}
	if c.playing(line).route != 1 {
		t.Fatal("same-site alternate")
	}
	line.source.sel = watchFilm().hit.source.sel
	if c.playing(line) != c {
		t.Fatal("cross-subscription playback moved bookmark")
	}
	line.source = d.hit.source
	d.detail.Routes[1].Episodes = d.detail.Routes[1].Episodes[:2]
	if c.playing(line) != c {
		t.Fatal("missing next episode")
	}
	reply, ok := decodePlayback([]byte(`{"url":["高清","https://cdn.example/1.mp4","原画","https://cdn.example/2.mp4"]}`))
	if !ok {
		t.Fatal("decode")
	}
	r := &vodResolver{reply: reply, preferred: "原画"}
	seen := map[string]bool{}
	for _, label := range []string{"原画", "高清"} {
		if _, err := r.next(t.Context(), vodProfile{}, "https://site.example", seen); err != nil || r.qualityLabel() != label || r.choices[0].Name != "高清" {
			t.Fatal(label, err, r.choices)
		}
	}
}

func TestVODReopenSavedSource(t *testing.T) {
	changed := false
	calls := 0
	p := testVOD(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/root":
			return `{"urls":[{"url":"./one"},{"url":"./two"}]}`
		case "/one":
			if changed {
				return "invalid"
			}
			return vodDoc
		case "/two":
			return vodDoc
		case "/api.php/provide/vod":
			calls++
			return `{"list":[{"vod_id":"7","vod_name":"星河","vod_play_from":"主线","vod_play_url":"第1集$https://cdn.example/file.mp4"}]}`
		}
		t.Fatal(r.URL)
		return ""
	})
	sel, err := p.selectSub(t.Context(), tvbox.Subscription{Name: "剧集", URL: "https://lists.example/root"}, "")
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.film(t.Context(), vodHit{source: vodSource{sel: sel, page: vodPage{site: sel.cfg.Sites[0]}}, item: searchResult{ID: "7"}})
	if err != nil {
		t.Fatal(err)
	}
	st := tvbox.NewStore(p.dir).LoadState()
	ref := d.bookmark()
	if reopened, err := p.reopen(t.Context(), st, ref); err != nil || reopened.bookmark() != ref || calls != 2 {
		t.Fatal(err, ref, calls)
	}
	changed = true
	if _, err := p.reopen(t.Context(), st, ref); !errors.Is(err, errWatchSource) || calls != 2 {
		t.Fatal("followed fallback depot", err, calls)
	}
	if _, err := p.reopen(t.Context(), tvbox.State{}, ref); !errors.Is(err, errWatchSource) {
		t.Fatal(err)
	}
}

func TestVODWatchUI(t *testing.T) {
	d := watchFilm()
	ref := d.bookmark()
	h := (vodCursor{d, 0, 1}).checkpoint("高清")
	h.Position = 12 * time.Second
	h.Duration = 60 * time.Second
	store := tvbox.NewStore("")
	_ = store.SaveHistory(h)
	_, _ = store.ToggleFavorite(ref)
	m := vodManager{watch: store, revision: ui.NewSignal(0), task: mobileTask{a: &app{}, busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	selected := ui.NewSignal(siteVOD)
	var opened tvbox.FavoriteEntry
	var resume bool
	var pos time.Duration
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			sourceTabs(selected, siteVOD, vodFavorites, vodHistory)
			ui.Dynamic(func() {
				if kind := selected.Get(); kind != siteVOD {
					m.watchRows(kind, ui.NewSignal(""), func(f tvbox.FavoriteEntry, start bool) { opened, resume = f, start })
				}
			})
			m.favoriteButton(ref)
			m.resumeButtons(d, func(c vodCursor, at time.Duration) {
				if c.index != 1 {
					t.Error(c)
				}
				pos = at
			})
		})
	}, 430, 900)
	defer tt.Close()
	if !tt.HasText("取消收藏") || tt.Click("继续播放 · 第2集") != nil || pos != 12*time.Second || tt.Click("从头播放 · 第2集") != nil || pos != 0 {
		t.Fatal(tt.Texts(), pos)
	}
	if tt.Click(vodFavorites) != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if tt.Click("星河") != nil || opened.VodID != "7" || resume || tt.Click(siteVOD) != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if tt.Click(vodHistory) != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if tt.Click("星河 · 第2集 · 00:12 / 01:00") != nil || !resume || !tt.HasText("清空观看历史") {
		t.Fatal(tt.Texts())
	}
}

func TestVODWatchRejectsMismatchedHistory(t *testing.T) {
	d := watchFilm()
	c := vodCursor{d, 0, 0}
	for _, change := range []func(*tvbox.HistoryEntry){
		func(h *tvbox.HistoryEntry) { h.SubscriptionID = "two" },
		func(h *tvbox.HistoryEntry) { h.Depot = "https://lists.example/other" },
		func(h *tvbox.HistoryEntry) { h.Title = "另一部" },
		func(h *tvbox.HistoryEntry) { h.EpisodeIdx = -1 },
	} {
		h := c.checkpoint("原画")
		change(&h)
		m := vodManager{watch: tvbox.NewStore("")}
		if err := m.watch.SaveHistory(h); err != nil {
			t.Fatal(err)
		}
		if saved, ok := m.history(d.bookmark()); ok || saved != (tvbox.HistoryEntry{}) {
			t.Fatal("wrong route or quality", saved)
		}
		if _, ok := restoreVOD(d, h); ok {
			t.Fatal("restored unrelated history", h)
		}
	}
}

func TestVODWatchFinishedButtons(t *testing.T) {
	d := watchFilm()
	for _, index := range []int{1, 2} {
		c := vodCursor{d, 0, index}
		h := c.checkpoint("")
		h.Finished = true
		m := vodManager{watch: tvbox.NewStore(""), revision: ui.NewSignal(0), task: mobileTask{busy: ui.NewSignal(false)}}
		if err := m.watch.SaveHistory(h); err != nil {
			t.Fatal(err)
		}
		var target vodCursor
		tt := newTestUI(t, func() {
			ui.Column().Children(func() {
				m.resumeButtons(d, func(chosen vodCursor, at time.Duration) {
					target = chosen
					if at != 0 {
						t.Error("resumed at the end")
					}
				})
			})
		}, 430, 600)
		defer tt.Close()
		if index == 1 {
			if tt.Click("播放下一集 · 第3集") != nil || target.index != 2 || tt.Click("从头播放 · 第2集") != nil || target != c {
				t.Fatal(tt.Texts())
			}
		} else if tt.Click("重新播放 · 第3集") != nil || target != c {
			t.Fatal(tt.Texts())
		}
	}
}
