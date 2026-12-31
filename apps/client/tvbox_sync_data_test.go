package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func newSyncTestProfile(t *testing.T, id string) (vodProfile, *tvbox.Store, *vodFilm) {
	t.Helper()
	p := vodProfile{dir: t.TempDir()}
	var cache vodWatchCache
	f := watchFilm()
	f.hit.source.sel.sub.ID = id
	sub := f.hit.source.sel.sub
	sub.UserAgent = "secret-ua"
	st := tvbox.State{Subscriptions: []tvbox.Subscription{sub}, ActiveSubID: id, ActiveSiteKey: "demo", ActiveDepotURL: f.hit.source.sel.cfg.ActiveDepot, TMDBKey: "secret-tmdb", PanCookies: map[string]string{"quark": "secret-cookie"}}
	if err := tvbox.NewStore(p.dir).SaveState(st); err != nil {
		t.Fatal(err)
	}
	return p, cache.open(p.dir), f
}

func syncRaw(t *testing.T, p vodProfile, w *tvbox.Store) []byte {
	t.Helper()
	raw, err := syncSnapshot(p, w)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestSyncPortableSelectiveRestore(t *testing.T) {
	p, w, f := newSyncTestProfile(t, "first")
	ref := f.bookmark()
	if _, err := w.ToggleFavorite(ref); err != nil {
		t.Fatal(err)
	}
	h := (vodCursor{f, 1, 1}).checkpoint("高清")
	h.Position = 24 * time.Second
	h.CoverURL = "https://img.example/secret-cover"
	if err := w.SaveHistory(h); err != nil {
		t.Fatal(err)
	}
	if _, err := w.SetDanmakuSource("https://dan.example/api"); err != nil {
		t.Fatal(err)
	}
	rule := tvbox.SkipRule{IntroSec: 61, OutroSec: 45}
	if _, err := w.SetSkipRule(ref.SiteKey, ref.VodID, rule); err != nil {
		t.Fatal(err)
	}
	lib := tvbox.RemoteLibrary{ID: "auth-secret-key", Name: "电影", Kind: tvbox.RemoteWebDAV, BaseURL: "https://dav.example/media", Username: "secret-user", Password: "secret-pass", Token: "secret-token"}
	if _, _, err := libraryStore(p.dir).AddLibrary(lib); err != nil {
		t.Fatal(err)
	}
	raw := syncRaw(t, p, w)
	if bytes.Contains(raw, []byte("secret-")) || bytes.Contains(raw, []byte("cdn.example")) {
		t.Fatalf("leaked a secret: %s", raw)
	}
	if text, err := syncPreview(raw); err != nil || !strings.Contains(text, "历史 1") {
		t.Fatal(text, err)
	}

	dst, watch, film := newSyncTestProfile(t, "other")
	key := film.bookmark().SiteKey
	st, err := syncRestore(dst, watch, raw, syncHistory)
	if err != nil || len(st.Subscriptions) != 1 || st.Subscriptions[0].UserAgent != "secret-ua" || len(watch.Favorites()) != 0 || len(libraryStore(dst.dir).LoadState().Libraries) != 0 || watch.LoadState().DanmakuSource != "" {
		t.Fatal(st, err)
	}
	got, ok := watch.LookupHistory(key, ref.VodID)
	if !ok || got.SubscriptionID != "other" || got.Position != h.Position || got.CoverURL != "" || got.EpisodeKey != h.EpisodeKey {
		t.Fatal(got)
	}
	st, err = syncRestore(dst, watch, raw, syncAll)
	if err != nil || st.TMDBKey != "secret-tmdb" || st.ActiveSubID != "other" || st.ActiveSiteKey != "demo" || st.ActiveDepotURL != ref.Depot || watch.GetSkipRule(key, ref.VodID) != rule || !watch.IsFavorite(key, ref.VodID) || watch.LoadState().DanmakuSource != "https://dan.example/api" {
		t.Fatal(err, st, watch.SnapshotWatch())
	}
	libs := libraryStore(dst.dir).LoadState().Libraries
	if len(libs) != 1 || privateLibrary(libs[0]) || !managedLibrary(libs[0]) || libs[0].Password != "" || libs[0].Name != "电影" {
		t.Fatal(libs)
	}
	if _, err = syncRestore(dst, watch, raw, syncAll); err != nil || len(watch.History()) != 1 || len(watch.Favorites()) != 1 || len(libraryStore(dst.dir).LoadState().Libraries) != 1 {
		t.Fatal(err)
	}
}

func TestSyncConcurrentProgressAndTombstones(t *testing.T) {
	a, wa, f := newSyncTestProfile(t, "a")
	h := (vodCursor{f, 0, 0}).checkpoint("高清")
	h.Position, h.UpdatedAt = 9*time.Second, time.Now().Add(-time.Hour)
	if err := wa.SaveHistory(h); err != nil {
		t.Fatal(err)
	}
	if _, err := wa.ToggleFavorite(f.bookmark()); err != nil {
		t.Fatal(err)
	}
	if _, err := wa.SetSkipRule(h.SiteKey, h.VodID, tvbox.SkipRule{IntroSec: 42}); err != nil {
		t.Fatal(err)
	}
	if _, err := wa.SetDanmakuSource("https://dan.example/api"); err != nil {
		t.Fatal(err)
	}
	old := syncRaw(t, a, wa)

	b, wb, g := newSyncTestProfile(t, "b")
	if _, err := syncRestore(b, wb, old, syncAll); err != nil {
		t.Fatal(err)
	}
	latest := (vodCursor{g, 0, 1}).checkpoint("原画")
	var group sync.WaitGroup
	for i := range 8 {
		group.Go(func() {
			if _, err := syncRestore(b, wb, old, syncAll); err != nil {
				t.Error(err)
			}
		})
		latest.Position = time.Duration(i+1) * time.Second
		if err := wb.SaveHistory(latest); err != nil {
			t.Fatal(err)
		}
		group.Go(func() {
			if err := wb.FlushHistory(); err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	got := tvbox.NewStore(filepath.Join(b.dir, "watch")).History()
	if len(got) != 1 || got[0].Position != latest.Position || got[0].EpisodeIdx != 1 {
		t.Fatal(got)
	}
	newer := syncRaw(t, b, wb)
	for _, pair := range [][2][]byte{{newer, old}, {old, newer}} {
		raw, err := syncMerge(pair[0], pair[1])
		if err != nil {
			t.Fatal(err)
		}
		d, err := decodeSyncFile(raw)
		if err != nil || len(d.History) != 1 || d.History[0].Position != latest.Position || len(d.Favorites) != 1 {
			t.Fatal(err, d)
		}
	}
	if err := wb.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	if _, err := wb.ToggleFavorite(g.bookmark()); err != nil {
		t.Fatal(err)
	}
	if _, err := wb.SetDanmakuSource(""); err != nil {
		t.Fatal(err)
	}
	if _, err := wb.SetSkipRule(latest.SiteKey, latest.VodID, tvbox.SkipRule{}); err != nil {
		t.Fatal(err)
	}
	deleted := syncRaw(t, b, tvbox.NewStore(filepath.Join(b.dir, "watch")))
	merged, err := syncMerge(deleted, old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := syncRestore(a, wa, merged, syncAll); err != nil {
		t.Fatal(err)
	}
	if len(wa.History()) != 0 || len(wa.Favorites()) != 0 || len(wa.LoadState().SkipRules) != 0 || wa.LoadState().DanmakuSource != "" {
		t.Fatal(wa.SnapshotWatch())
	}
}

func TestSyncLegacyAndRollback(t *testing.T) {
	p, w, f := newSyncTestProfile(t, "first")
	src := f.hit.source
	site := src.page.site
	ref := f.bookmark()
	ref.SiteKey = phoneKey(src.sel.sub.ID, src.sel.sub.URL, src.sel.cfg.ActiveDepot, site.Key, site.Type, site.API, site.Ext, site.Jar)
	if _, err := w.ToggleFavorite(ref); err != nil {
		t.Fatal(err)
	}
	raw := syncRaw(t, p, w)
	dst := vodProfile{dir: t.TempDir()}
	var cache vodWatchCache
	watch := cache.open(dst.dir)
	if _, err := syncRestore(dst, watch, raw, syncFavorites); err == nil || len(watch.Favorites()) > 0 {
		t.Fatal("dangling favorites", err)
	}
	if err := os.MkdirAll(filepath.Join(dst.dir, "watch", "tvbox-favorites.json"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := syncRestore(dst, watch, raw, syncAll); err == nil || len(tvbox.NewStore(dst.dir).LoadState().Subscriptions) != 0 || len(watch.Favorites()) != 0 {
		t.Fatal("partial restore", err)
	}
	if err := os.Remove(filepath.Join(dst.dir, "watch", "tvbox-favorites.json")); err != nil {
		t.Fatal(err)
	}
	st, err := syncRestore(dst, watch, raw, syncAll)
	if err != nil || len(st.Subscriptions) != 1 || st.Subscriptions[0].ID == "first" || len(watch.Favorites()) != 1 {
		t.Fatal(st, err)
	}
	src.sel.sub = st.Subscriptions[0]
	if !src.matchesWatchKey(watch.Favorites()[0].SiteKey) {
		t.Fatal("legacy key could not reopen")
	}
	legacy, _ := json.Marshal(tvbox.NewStore(p.dir).LoadState())
	st, err = syncRestore(dst, watch, legacy, syncAll)
	if err != nil || len(st.Subscriptions) != 1 || st.Subscriptions[0].UserAgent != "" || st.PanCookies != nil || st.TMDBKey != "" {
		t.Fatal(st, err)
	}
	for _, invalid := range []string{"{}", `{"version":2,"state":{}}`, `{"version":1}`, strings.Repeat("x", tvbox.BackupMaxBytes+1)} {
		if _, err := syncPreview([]byte(invalid)); err == nil {
			t.Fatal("accepted invalid file")
		}
	}
}
