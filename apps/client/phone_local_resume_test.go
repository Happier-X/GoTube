package main

import (
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestLocalResumeWhileUploadBlocked(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	c := newAPIClient("https://site.example", "test")
	h := newEpisodeHistory(store, c.base, "viewer")
	a := &app{api: c, episodeHistory: h}
	// Reserve the cloud queue without letting it finish.
	release := c.queueHistoryMutation(func() error { return nil })
	defer release()
	item := searchResult{ID: "1", Source: "tv", Title: "同名剧", Year: "2026", Episodes: make([]string, 8)}
	for _, seconds := range []int64{52, 21} {
		a.saveProgress(c, &item, 2, videoState{Ready: true, PositionMS: seconds * 1000, DurationMS: 90000}, false)
	}
	select {
	case <-h.diskTail:
	case <-time.After(2 * time.Second):
		t.Fatal("disk snapshot blocked by upload")
	}
	for _, history := range []*episodeHistory{h, newEpisodeHistory(store, c.base, "viewer")} {
		got, ep := history.latest(&item)
		if got.Index != 3 || got.resumeSeconds() != 21 || !ep.Pending {
			t.Fatal(got, ep)
		}
		stale := libraryEntry{playRecord: playRecord{Index: 8, PlayTime: 73, TotalTime: 90, SaveTime: got.SaveTime - 1}}
		if r := history.reconcile(&item, stale); r.Index != 3 || r.resumeSeconds() != 21 {
			t.Fatal("older remote replaced local", r)
		}
		if r := history.reconcile(&item, libraryEntry{}); r.Index != 3 {
			t.Fatal("empty server erased unsynced progress")
		}
	}
	if got, _ := newEpisodeHistory(store, c.base, "another").latest(&item); got.Index != 0 {
		t.Fatal("wrong account")
	}
}

func TestLocalResumeCompletionAndRemoteChanges(t *testing.T) {
	h := newEpisodeHistory(nil, "site", "viewer")
	item := searchResult{ID: "1", Source: "tv", Title: "同名剧", Year: "2026", Episodes: make([]string, 8)}
	now := time.Now().UnixMilli()
	put := func(index int, seconds float64, ms int64) {
		h.record(&item, playRecord{Index: index, PlayTime: seconds, TotalTime: 90.5, SaveTime: ms}, true)
	}
	put(8, 50, now-3000)
	put(3, 35, now-2000)
	rev := h.revision
	put(3, 90.5, now-1000)
	h.confirm(progressIdentity(&item), 2, rev)
	local, ep := h.latest(&item)
	if !ep.Pending || !local.finished() || local.Index != 3 || h.position(progressIdentity(&item), 2) != 0 {
		t.Fatal(local, ep)
	}
	if next := episodeStartFor(local, 8, map[int]bool{3: true}); next.index != 4 || next.seconds != 0 {
		t.Fatal(next)
	}
	other := item
	other.Source = "other"
	if r := h.reconcile(&other, libraryEntry{}); r.Index != 3 {
		t.Fatal("missing progress for alternative source cleared watched source")
	}
	remote := libraryEntry{playRecord: playRecord{Index: 2, PlayTime: 11, TotalTime: 90, SaveTime: now}}
	if got := h.reconcile(&item, remote); got.Index != 2 || got.resumeSeconds() != 11 {
		t.Fatal(got)
	}
	if got, latest := h.latest(&item); got.Index != 2 || latest.Pending {
		t.Fatal("newer cloud progress not cached")
	}
	if got := h.reconcile(&item, libraryEntry{}); got.Index != 0 {
		t.Fatal("remote deletion ignored", got)
	}
}

func TestPhoneMovieResumeBeforeNetwork(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	c := newAPIClient("https://site.example", "test")
	item := searchResult{ID: "7", Source: "movie", Title: "电影", Year: "2026", Episodes: []string{"media"}}
	h := newEpisodeHistory(store, c.base, "viewer")
	record := playRecord{Index: 1, PlayTime: 126, TotalTime: 3600, SaveTime: time.Now().UnixMilli()}
	if err := h.record(&item, record, true)(); err != nil {
		t.Fatal(err)
	}
	h.confirm(progressIdentity(&item), 0, h.revision)
	<-h.diskTail
	a := &app{api: c, router: ui.NewRouter("/detail/movie/7"), historyRevision: ui.NewSignal(0), episodeHistory: newEpisodeHistory(store, c.base, "viewer")}
	tt := ui.NewTester(func() {
		resume := a.detailProgress(&item, func() bool { return true })
		a.phonePlayAction(&item, newEpisodeView(&item, -1), resume)
	}, 360, 640)
	defer tt.Close()
	if err := tt.Click("继续播放"); err != nil || a.router.Location() != "/play/movie/7/0?position=126" {
		t.Fatal(err, a.router.Location())
	}
	item.ID = "8"
	if e, _ := a.episodeHistory.latest(&item); e.Index != 0 {
		t.Fatal("different movie")
	}
}

func TestShortResumeNetworkBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "user")
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		})
		start := time.Now()
		local := libraryEntry{playRecord: playRecord{Index: 6, PlayTime: 12, SaveTime: start.UnixMilli()}}
		if v := c.shortResume(t.Context(), local, false, "cms", "1"); v.Index != 6 || time.Since(start) != 0 {
			t.Fatal(v)
		}
		local.SaveTime = start.Add(-time.Minute).UnixMilli()
		if v := c.shortResume(t.Context(), local, false, "cms", "1"); v.Index != 6 || time.Since(start) != 350*time.Millisecond {
			t.Fatal(v, time.Since(start))
		}
		c.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) { return updateResponse(200, "{}"), nil })
		if v := c.shortResume(t.Context(), local, true, "cms", "1"); v.Index != 6 {
			t.Fatal("lost unsynced local progress")
		}
		if v := c.shortResume(t.Context(), local, false, "cms", "1"); v.Index != 0 {
			t.Fatal("ignored remote removal")
		}
	})
}
