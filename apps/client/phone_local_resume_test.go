package main

import (
	"net/http"
	"runtime"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPartialResumeConflictingEpisode(t *testing.T) {
	d := recoveryItem("a")
	d.Episodes = []string{"one", "two", "three"}
	d.EpisodeTitles = []string{"EP01", "EP02", "EP03"}
	row := libraryEntry{Source: "b", ID: "1", playRecord: playRecord{
		Title: d.Title, Year: d.Year, Index: 2, TotalEpisodes: 3, EpisodeLabel: "EP02",
		PlayTime: 76, SaveTime: time.Now().UnixMilli(),
	}}
	c := newAPIClient("https://site.example", "tok")
	c.historyProgress = indexProgress([]libraryEntry{row})
	h := newEpisodeHistory(nil, "site", "viewer")
	h.record(&d, row.playRecord, true)
	original := d
	for _, tc := range []struct {
		titles []string
		want   int
	}{
		{[]string{"第２集"}, 0},
		{[]string{"第２集", ""}, 0},
		{[]string{"第２集", "EP02"}, 0},
		{[]string{"EP01"}, 2},
		{[]string{"EP03", "第２集"}, 2},
		{[]string{"第２集", "EP01", "EP03"}, 1},
	} {
		d.EpisodeTitles = tc.titles
		local, _ := h.latest(&d)
		cloud := (*episodeHistory)(nil).reconcile(&d, row)
		shared := c.sharedResume(nil, &d, libraryEntry{})
		for name, got := range map[string]libraryEntry{"local": local, "cloud": cloud, "shared": shared} {
			if got.Index != tc.want || tc.want > 0 && got.PlayTime != 76 {
				t.Errorf("%s %q: got slot %d at %v, want %d", name, tc.titles, got.Index, got.PlayTime, tc.want)
			}
		}
		if tc.want == 0 && sameEpisode(original, d, 1) {
			t.Errorf("accepted stale playback slot for %q", tc.titles)
		}
	}
}

func TestLocalResumeMissingNumberAfterRefresh(t *testing.T) {
	d := recoveryItem("a")
	cloud := libraryEntry{playRecord: playRecord{Index: 1, EpisodeLabel: "EP03", PlayTime: 76, SaveTime: time.Now().UnixMilli()}}
	for _, titles := range [][]string{{"EP02"}, {"预告"}, nil, {"EP02", "EP01"}} {
		d.Episodes = []string{"two", "one", "extra"}
		if len(titles) == 1 {
			d.Episodes = d.Episodes[:1]
		}
		d.EpisodeTitles = titles
		if got := (*episodeHistory)(nil).reconcile(&d, cloud); got.Index != 0 {
			t.Errorf("EP03 reused slot of %v: %+v", titles, got)
		}
	}
	d.Episodes = []string{"three", "two", "one"}
	d.EpisodeTitles = []string{"EP03", "EP02", "EP01"}
	h := newEpisodeHistory(nil, "site", "viewer")
	h.record(&d, cloud.playRecord, true)
	d.EpisodeTitles = nil
	if got, _ := h.latest(&d); got.Index != 0 {
		t.Errorf("unverified reverse slot: %v", got)
	}
	d.EpisodeTitles = []string{"EP03"}
	if got, _ := h.latest(&d); got.Index != 1 || got.PlayTime != 76 {
		t.Errorf("explicit partial label lost: %v", got)
	}
}

func TestLocalResumeCloudReplayAfterPreviewChange(t *testing.T) {
	plain := recoveryItem("a")
	plain.Episodes = []string{"one", "two"}
	mixed := plain
	mixed.Episodes = []string{"p", "one", "two"}
	mixed.EpisodeTitles = []string{"预告", "", ""}
	named := mixed
	named.EpisodeTitles = []string{"预告", "第1集", "第2集"}
	for _, pair := range [][2]searchResult{{plain, mixed}, {mixed, plain}, {plain, named}, {named, plain}} {
		h := newEpisodeHistory(nil, "site", "viewer")
		cloud := libraryEntry{Source: "a", ID: "1", playRecord: playRecord{Index: 2, PlayTime: 76, SaveTime: time.Now().UnixMilli()}}
		h.record(&pair[0], cloud.playRecord, false)
		if got, _ := h.latest(&pair[1]); got.Index != 0 {
			t.Fatal("local matched shifted slot", got)
		}
		if got := h.reconcile(&pair[1], cloud); got.Index != 0 {
			t.Errorf("cloud restored rejected slot: %v", got)
		}
		if got, _ := h.latest(&pair[1]); got.Index != 0 {
			t.Errorf("cloud polluted local positions: %v", got)
		}
		if got := h.reconcile(&pair[0], cloud); got.Index != 2 || got.PlayTime != 76 {
			t.Errorf("original slot lost: %v", got)
		}
	}
}

func TestLocalResumeManyInterleavedPreviews(t *testing.T) {
	d := recoveryItem("a")
	d.Year = ""
	h := newEpisodeHistory(nil, "site", "user")
	for i := 0; i < 25; i++ {
		d.Episodes = append(d.Episodes, "preview", "movie")
		d.EpisodeTitles = append(d.EpisodeTitles, "预告", "")
		h.checkpoint(&d, 2*i+1, int64(i+10))
	}
	positions := h.episodePositions(&d)
	for i := 0; i < 25; i++ {
		if positions[2*i+1].seconds != int64(i+10) {
			t.Fatalf("lost progress at %d", 2*i+1)
		}
	}
}

func TestLocalResumeShiftedUnnamedSlot(t *testing.T) {
	a, b := recoveryItem("a"), recoveryItem("b")
	a.Episodes = []string{"one", "two"}
	b.Episodes = []string{"p", "one", "two"}
	b.EpisodeTitles = []string{"预告", "", ""}
	store := &deviceStore{dir: t.TempDir()}
	h := newEpisodeHistory(store, "site", "viewer")
	h.checkpoint(&a, 1, 76)
	if got, _ := h.latest(&b); got.Index != 0 {
		t.Errorf("second episode applied to first: %+v", got)
	}
	if err := h.checkpoint(&b, 1, 9)(); err != nil {
		t.Fatal(err)
	}
	h = newEpisodeHistory(store, "site", "viewer")
	if got, _ := h.latest(&a); got.Index != 2 || got.PlayTime != 76 {
		t.Errorf("second episode overwritten: %+v", got)
	}
	if got, _ := h.latest(&b); got.Index != 2 || got.PlayTime != 9 {
		t.Errorf("first episode lost: %+v", got)
	}
}

func TestLocalResumeExtrasDoNotReplaceMain(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	c := newAPIClient("https://site.example", "test")
	h := newEpisodeHistory(store, c.base, "viewer")
	a := &app{api: c, episodeHistory: h}
	d := searchResult{Source: "tv", ID: "1", Title: "剧", Year: "2026", Episodes: []string{"preview", "one", "two", "extra"}, EpisodeTitles: []string{"预告", "第1集", "第2集", "花絮"}}
	a.saveProgress(c, &d, 2, videoState{Ready: true, PositionMS: 76000, DurationMS: 90000}, false)
	rev := h.revision
	if h.diskTail == nil {
		t.Fatal("main episode not persisted")
	}
	for _, i := range []int{0, 3} {
		a.saveProgress(c, &d, i, videoState{Ready: true, PositionMS: 9000, DurationMS: 12000}, false)
	}
	<-h.diskTail
	if h.revision != rev {
		t.Errorf("extras replaced pending revision: %d -> %d", rev, h.revision)
	}
	for _, history := range []*episodeHistory{h, newEpisodeHistory(store, c.base, "viewer")} {
		got, _ := history.latest(&d)
		if got.Index != 3 || got.PlayTime != 76 {
			t.Errorf("resume index=%d at %v", got.Index, got.PlayTime)
		}
		if row := history.historyOverlay()[phoneKey("tv+1")]; row.index != 3 || row.ep.Seconds != 76 {
			t.Errorf("card index=%d at %d", row.index, row.ep.Seconds)
		}
	}
}

func TestLocalResumePreviewOnly(t *testing.T) {
	for _, d := range []searchResult{
		{Source: "tv", Episodes: []string{"p"}, EpisodeTitles: []string{"预告"}},
		{Source: "tv", Episodes: []string{"p", "e"}, EpisodeTitles: []string{"预告", "花絮"}},
		{Source: "tv", short: true, Episodes: []string{"p", "one"}, EpisodeTitles: []string{"预告", "1"}},
		{Source: "tv", live: true, Episodes: []string{"p", "one"}, EpisodeTitles: []string{"预告", "1"}},
		{Source: "directplay", Episodes: []string{"p", "one"}, EpisodeTitles: []string{"预告", "1"}},
	} {
		if supplementalEpisode(&d, 0) {
			t.Errorf("suppressed independent progress for %s %v", d.Source, d.EpisodeTitles)
		}
	}
}

func TestLocalResumeCloudMainAfterPreview(t *testing.T) {
	d := searchResult{Source: "tv", ID: "1", Title: "剧", Year: "2026", Episodes: []string{"p", "one"}, EpisodeTitles: []string{"花絮", "第1集"}}
	now := time.Now().UnixMilli()
	for _, stamp := range []int64{now - 1000, now} {
		h := newEpisodeHistory(nil, "site", "user")
		h.record(&d, playRecord{Index: 1, PlayTime: 9, SaveTime: now}, true)
		cloud := libraryEntry{playRecord: playRecord{Index: 2, PlayTime: 76, SaveTime: stamp}}
		got := h.reconcile(&d, cloud)
		local, _ := h.latest(&d)
		if got.Index != 2 || got.PlayTime != 76 || local.Index != 2 || local.PlayTime != 76 {
			t.Fatal(got, local)
		}
	}
}

func TestLocalResumeLegacyExtras(t *testing.T) {
	d := searchResult{Source: "tv", ID: "1", Title: "剧", Year: "2026", Episodes: []string{"preview", "one", "two"}, EpisodeTitles: []string{"EP01 预告", "第1集", "第2集"}}
	h := newEpisodeHistory(nil, "site", "user")
	now := time.Now().UnixMilli()
	h.record(&d, playRecord{Index: 3, PlayTime: 76, SaveTime: now - 100}, true)
	h.record(&d, playRecord{Index: 1, PlayTime: 9, SaveTime: now}, true)
	if got, _ := h.latest(&d); got.Index != 3 || got.PlayTime != 76 {
		t.Errorf("old preview won: %d at %v", got.Index, got.PlayTime)
	}
	if p := h.episodePositions(&d); p[0].seconds != 9 || p[2].seconds != 76 {
		t.Error("manual positions lost", p)
	}
	for _, label := range []string{"", "EP01 预告"} {
		cloud := libraryEntry{playRecord: playRecord{Index: 1, EpisodeLabel: label, PlayTime: 11, SaveTime: now + 100}}
		if got := h.reconcile(&d, cloud); got.Index != 3 || got.PlayTime != 76 {
			t.Errorf("cloud preview won: %d at %v", got.Index, got.PlayTime)
		}
	}
}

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
		stale := libraryEntry{Index: 8, PlayTime: 73, TotalTime: 90, SaveTime: got.SaveTime - 1}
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
	if next := episodeStartFor(local, &item, map[int]bool{3: true}); next.index != 4 || next.seconds != 0 {
		t.Fatal(next)
	}
	other := item
	other.Source = "other"
	if r := h.reconcile(&other, libraryEntry{}); r.Index != 3 {
		t.Fatal("missing progress for alternative source cleared watched source")
	}
	remote := libraryEntry{Index: 2, PlayTime: 11, TotalTime: 90, SaveTime: now}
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
	// Start in fullscreen so the headless Android test needs no native window.
	a := &app{api: c, router: ui.NewRouter("/detail/movie/7"), fullscreen: ui.NewSignal(true), historyRevision: ui.NewSignal(0), episodeHistory: newEpisodeHistory(store, c.base, "viewer")}
	tt := newTestUI(t, func() {
		resume := a.detailProgress(&item, func() bool { return true })
		a.phonePlayAction(&item, newEpisodeView(&item, -1), resume)
	}, 360, 640)
	defer tt.Close()
	want := "/play/movie/7/0?position=126"
	if runtime.GOOS == "android" {
		want += playbackIdentityQuery(item, 0)
	}
	if err := tt.Click("继续播放"); err != nil || a.router.Location() != want {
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
		local := libraryEntry{Index: 6, PlayTime: 12, SaveTime: start.UnixMilli()}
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

func TestCrossSourceResumeAfterRestart(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	original := searchResult{Source: "a", ID: "1", Title: "心诉", Year: "2026", DoubanID: 123, Episodes: make([]string, 24), EpisodeTitles: []string{"第1集", "第2集"}}
	history := newEpisodeHistory(store, "site", "viewer")
	stamp := time.Now().UnixMilli()
	history.record(&original, playRecord{Index: 1, PlayTime: 98, SaveTime: stamp}, true)
	if err := history.record(&original, playRecord{Index: 2, PlayTime: 370, SaveTime: stamp}, true)(); err != nil {
		t.Fatal(err)
	}
	h := newEpisodeHistory(store, "site", "viewer")
	other := searchResult{Source: "b", ID: "2", Title: "心 诉", Year: "2026"}
	if got, _ := h.latest(&other); got.Index != 2 || got.resumeSeconds() != 370 {
		t.Fatal("missing initial progress", got)
	}
	other.Episodes = make([]string, 18)
	other.EpisodeTitles = []string{"EP01", "EP02"}
	v := phoneEpisodeView{history: h, progressDetail: &other}
	if v.resume(0) != 98 || v.resume(1) != 370 {
		t.Fatal("lost per-episode position")
	}
	if got, _ := h.latest(&other); got.Index != 2 || got.resumeSeconds() != 370 {
		t.Fatal("lost progress", got)
	}
	for _, change := range []func(*searchResult){
		func(d *searchResult) { d.DoubanID = 999 }, func(d *searchResult) { d.Year = "2025"; d.DoubanID = 123 },
		func(d *searchResult) { d.Title = "心诉 第二季" }, func(d *searchResult) { d.short = true },
		func(d *searchResult) { d.EpisodeTitles = []string{"EP02", "EP01"} }, func(d *searchResult) { d.Episodes = []string{"one"} },
	} {
		d := other
		change(&d)
		if got, _ := h.latest(&d); got.Index != 0 {
			t.Fatal("unexpected reuse", d, got)
		}
	}
	h.record(&original, playRecord{Index: 1, PlayTime: 14, SaveTime: stamp}, true)
	if got, _ := h.latest(&other); got.Index != 1 || got.resumeSeconds() != 14 {
		t.Fatal("rewatch after restart", got)
	}
	if got, _ := newEpisodeHistory(store, "site", "other").latest(&other); got.Index != 0 {
		t.Fatal("wrong user")
	}
}

func TestCrossSourceResumeBeforeDetail(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		switch req.URL.Path {
		case playRecordsPath:
			return updateResponse(200, "{}"), nil
		case "/api/source-detail":
			<-req.Context().Done()
			return nil, req.Context().Err()
		default:
			return updateResponse(500, ""), nil
		}
	})
	h.index, h.position = 0, 0
	h.client.historyProgress = indexProgress([]libraryEntry{{Source: "b", ID: "2", playRecord: playRecord{Title: "剧", Year: "2026", Index: 2, PlayTime: 370, SaveTime: 20}}})
	h.watch = &watchResume{history: newEpisodeHistory(nil, "site", "viewer")}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.position == 370 })
	if h.index != 1 {
		t.Fatal("wrong backup episode", h.index)
	}
}

func TestPendingHistoryOverlay(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	c := newAPIClient("https://site.example", "tok")
	h := newEpisodeHistory(store, c.base, "a")
	d := searchResult{Title: "心诉", Year: "2026", Source: "a", ID: "1", Episodes: []string{"one", "two"}}
	now := time.Now().UnixMilli()
	local := playRecord{Title: d.Title, Year: d.Year, Index: 2, PlayTime: 370, TotalTime: 2400, SaveTime: now}
	if err := h.record(&d, local, true)(); err != nil {
		t.Fatal(err)
	}
	p := h.historyOverlay()
	old := libraryEntry{Source: "a", ID: "1", playRecord: playRecord{Title: d.Title, Year: d.Year, Index: 1, PlayTime: 12, SaveTime: now - 100}}
	second := old
	second.Source = "b"
	second.SaveTime = now - 20
	for _, snapshot := range []historyOverlay{p, newEpisodeHistory(store, c.base, "a").historyOverlay()} {
		rows := snapshot.merge(c, []libraryEntry{second, old})
		if len(rows) != 2 || rows[0].Source != "a" || rows[0].Index != 2 || rows[0].PlayTime != 370 || len(groupedHistory(rows)) != 1 {
			t.Fatal(rows)
		}
		if indexProgress(rows).favoriteIndex(second) != 2 {
			t.Fatal("stale favorite")
		}
		newer := old
		newer.SaveTime = now + 1
		if got := snapshot.merge(c, []libraryEntry{newer}); got[0] != newer {
			t.Fatal(got)
		}
		oldSeason := old
		oldSeason.Year = "2024"
		if got := snapshot.merge(c, []libraryEntry{oldSeason}); got[0] != oldSeason {
			t.Fatal(got)
		}
	}
	if got := p.merge(c, nil); len(got) != 1 || got[0].Title != d.Title {
		t.Fatal("first upload failed", got)
	}
	c.scope = &sourceScope{}
	keys := []string{"a"}
	c.scope.keys.Store(&keys)
	if got := p.merge(c, nil); len(got) != 0 {
		t.Fatal("wrong scope")
	}
	h.prepareRemoval([]string{"a+1"}).commit()
	if len(h.historyOverlay()) != 0 {
		t.Fatal("removed row reappeared")
	}
}

func TestStalePendingChecksCloud(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path == playRecordsPath {
			return updateResponse(200, `{"a+1":{"index":2,"play_time":38,"save_time":`+strconv.FormatInt(time.Now().UnixMilli(), 10)+`}}`), nil
		}
		return playable("a"), nil
	})
	hist := newEpisodeHistory(nil, "site", "user")
	d := h.original
	d.Episodes = make([]string, 2)
	hist.record(&d, playRecord{Index: 1, PlayTime: 55, SaveTime: time.Now().Add(-time.Hour).UnixMilli()}, true)
	h.watch = &watchResume{history: hist}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.index != 1 || h.position != 38 || h.view.failed {
		t.Fatal(h.index, h.position, h.view)
	}
}

func TestReorderedSourceProgress(t *testing.T) {
	h := newEpisodeHistory(nil, "site", "user")
	d := searchResult{Source: "a", ID: "1", Title: "剧", Year: "2026", Episodes: []string{"a", "b"}, EpisodeTitles: []string{"EP01", "EP02"}}
	h.checkpoint(&d, 1, 45)
	key := progressIdentity(&d)
	stamp := h.shows[key][1].SavedMS
	h.confirm(key, 1, h.revision)
	legacy := libraryEntry{Source: d.Source, ID: d.ID, playRecord: playRecord{Index: 2, PlayTime: 45, SaveTime: stamp}}
	c := newAPIClient("https://site.example", "test")
	if got := h.historyOverlay().merge(c, []libraryEntry{legacy}); got[0].EpisodeLabel != "EP02" {
		t.Fatal(got)
	}
	newer := legacy
	newer.SaveTime++
	if got := h.historyOverlay().merge(c, []libraryEntry{newer}); got[0].EpisodeLabel != "" {
		t.Fatal("assigned stale episode")
	}
	d.EpisodeTitles = []string{"第2集", "第1集"}
	if got := h.reconcile(&d, legacy); got.Index != 1 || got.PlayTime != 45 {
		t.Fatal("site dropped episode number", got)
	}
	if got, _ := h.latest(&d); got.Index != 1 || got.PlayTime != 45 {
		t.Fatal("episode order changed", got)
	}
	cloud := libraryEntry{playRecord: playRecord{Index: 2, EpisodeLabel: "EP02", PlayTime: 45, SaveTime: time.Now().UnixMilli()}}
	if got := h.reconcile(&d, cloud); got.Index != 1 || got.PlayTime != 45 {
		t.Fatal("cloud episode was not relocated", got)
	}
	d.EpisodeTitles = []string{"第1集", "第2集"}
	if got := h.reconcile(&d, cloud); got.Index != 2 {
		t.Fatal("equivalent episode", got)
	}
	for _, titles := range [][]string{{"EP02", "第2集"}, {"EP01", "EP03"}, {"S01E02", "S02E02"}} {
		d.EpisodeTitles = titles
		if got := h.reconcile(&d, cloud); got.Index != 0 {
			t.Fatal("ambiguous or missing episode", got)
		}
	}
	if numberedEpisode("https://cdn.example/1") != "" || numberedEpisode("S02E03") != "S02E03" {
		t.Fatal("invalid episode label")
	}

}

func TestNewReleaseRetainsBothEpisodes(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	h := newEpisodeHistory(store, "site", "user")
	d := searchResult{Source: "a", ID: "1", Title: "剧", Year: "2026", Episodes: []string{"two", "one"}, EpisodeTitles: []string{"EP02", "EP01"}}
	h.checkpoint(&d, 0, 76)
	d.Episodes = []string{"three", "two", "one"}
	d.EpisodeTitles = []string{"EP03", "EP02", "EP01"}
	h.checkpoint(&d, 0, 12)
	if err := h.checkpoint(&d, 0, 35)(); err != nil {
		t.Fatal(err)
	}
	h = newEpisodeHistory(store, "site", "user")
	v := phoneEpisodeView{history: h, progressDetail: &d}
	if v.resume(0) != 35 || v.resume(1) != 76 || v.resume(2) != 0 {
		t.Fatal(v.positions)
	}
	row := h.historyOverlay()[phoneKey("a+1")]
	if row.index != 1 || row.ep.Number != "EP03" {
		t.Fatal(row)
	}
	h.confirm(progressStorageKey(&d, 0), 0, row.ep.Revision)
	if h.historyOverlay()[phoneKey("a+1")].ep.Pending {
		t.Fatal("acknowledged wrong episode")
	}
	if h.diskTail != nil {
		<-h.diskTail
	}
}
