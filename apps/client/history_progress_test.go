package main

import (
	"net/http"
	"testing"
	"time"
)

func TestShiftedSlotFavoriteProgress(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	d := recoveryItem("b")
	d.Episodes = []string{"p", "one", "two"}
	d.EpisodeTitles = []string{"花絮", "", ""}
	current := libraryEntry{Source: "a", ID: "1", playRecord: playRecord{Title: d.Title, Year: d.Year, Index: 1, TotalEpisodes: 3, SaveTime: time.Now().UnixMilli() - 1000}}
	other := current
	other.Source, other.Index, other.SaveTime = "b", 2, current.SaveTime+100
	for _, pending := range []bool{true, false} {
		h := newEpisodeHistory(nil, "site", "viewer")
		h.record(&d, other.playRecord, pending)
		for _, rows := range [][]libraryEntry{{other, current}, {current}} {
			if !pending && len(rows) == 1 {
				continue
			}
			progress := indexProgress(h.historyOverlay().merge(c, rows))
			if got := progress.favoriteIndex(current); got != 1 {
				t.Errorf("pending %v: unrelated favorite moved to %d", pending, got)
			}
			if got := progress.favoriteIndex(other); got != 2 {
				t.Errorf("pending %v: original slot lost, got %d", pending, got)
			}
		}
	}
}

func TestSharedResumeRejectsExtras(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	d := searchResult{Title: "剧", Year: "2026", Source: "a", ID: "1", Episodes: []string{"preview", "one", "two"}, EpisodeTitles: []string{"预告", "第1集", "第2集"}}
	current := libraryEntry{Source: "a", ID: "1", playRecord: playRecord{Title: "剧", Year: "2026", Index: 3, TotalEpisodes: 3, SaveTime: 10, PlayTime: 76}}
	other := current
	other.Source, other.Index, other.SaveTime, other.PlayTime = "b", 1, 20, 9
	c.historyProgress = indexProgress([]libraryEntry{other, current})
	if got := c.sharedResume(nil, &d, current); got != current {
		t.Error("anonymous slot pointed to preview", got)
	}
	other.EpisodeLabel = "EP01"
	c.historyProgress = indexProgress([]libraryEntry{other, current})
	if got := c.sharedResume(nil, &d, current); got.Index != 2 || got.PlayTime != 9 {
		t.Error("lost relocated episode", got)
	}
	other.EpisodeLabel = "预告"
	d.EpisodeTitles = []string{"1", "2", "3"}
	c.historyProgress = indexProgress([]libraryEntry{other, current})
	if got := c.sharedResume(nil, &d, current); got != current || c.historyProgress.favoriteIndex(current) != 3 {
		t.Error("shared trailer over main", got)
	}
}

func TestSharedResumeFromFavorite(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	requests := 0
	c.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		requests++
		return updateResponse(200, `{"a+1":{"title":"心诉","year":"2026","index":1,"play_time":50,"save_time":10},"b+2":{"title":"心诉","year":"2026","index":2,"play_time":370,"save_time":20}}`), nil
	})}
	rows, err := readLibrary(t.Context(), c, playRecordsPath)
	if err != nil || len(rows) != 2 {
		t.Fatal(err)
	}
	h := c.historyProgress
	if h.favoriteIndex(rows[1]) != 2 {
		t.Fatal("favorite still shows older source")
	}
	d := searchResult{Title: "心 诉", Source: "a", ID: "1", Year: "2026", Episodes: []string{"a", "b"}, EpisodeTitles: []string{"1", "第2集"}}
	if got := c.sharedResume(nil, &d, rows[1]); got.Index != 2 || got.restartOrResume() != 370 || requests != 1 {
		t.Fatal(got, requests)
	}
	newer := rows[1]
	newer.SaveTime = 30
	if c.sharedResume(nil, &d, newer) != newer {
		t.Fatal("newer progress lost")
	}
	for _, change := range []func(*searchResult){
		func(v *searchResult) { v.Year = "2025" }, func(v *searchResult) { v.Year = "" }, func(v *searchResult) { v.Title = "心诉 第二季" }, func(v *searchResult) { v.short = true }, func(v *searchResult) { v.Episodes = v.Episodes[:1] }, func(v *searchResult) { v.EpisodeTitles = []string{"1", "第3集"} },
	} {
		v := d
		change(&v)
		if c.sharedResume(nil, &v, rows[1]) != rows[1] {
			t.Fatal("unsafe reuse", v)
		}
	}
	c.scope = &sourceScope{}
	keys := []string{"b"}
	c.scope.keys.Store(&keys)
	if c.sharedResume(nil, &d, rows[1]) != rows[1] {
		t.Fatal("changed scope")
	}
	c.scope.keys.Store(nil)
	h.at = time.Now().Add(-3 * time.Minute)
	if c.sharedResume(nil, &d, rows[1]) != rows[1] {
		t.Fatal("expired history")
	}
	h.at = time.Now()
	write := c.queueHistoryMutation(func() error { return nil })
	if c.sharedResume(nil, &d, rows[1]) != rows[1] {
		t.Fatal("pending deletion")
	}
	if err := write(); err != nil {
		t.Fatal(err)
	}
}

func TestReorderedResumeAfterRestart(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	a := searchResult{Source: "a", ID: "1", Title: "心诉", Year: "2026", Episodes: []string{"one", "two", "three"}, EpisodeTitles: []string{"第1集", "第2集", "第3集"}}
	b := a
	b.Source = "b"
	b.EpisodeTitles = []string{"EP03", "EP02", "EP01"}
	b.Episodes = []string{"three", "two", "one"}
	h := newEpisodeHistory(store, "site", "user")
	h.checkpoint(&a, 0, 76)
	if got, _ := h.latest(&b); got.Index != 3 || got.PlayTime != 76 || got.watchEpisodeLabel() != "第 1 集" {
		t.Fatal(got)
	}
	if err := h.checkpoint(&b, 0, 35)(); err != nil {
		t.Fatal(err)
	}
	h = newEpisodeHistory(store, "site", "user")
	v := phoneEpisodeView{history: h, progressDetail: &a}
	if v.resume(0) != 76 || v.resume(2) != 35 || v.resume(1) != 0 {
		t.Fatal("provider index collision", v.positions)
	}
	if got, _ := h.latest(&a); got.Index != 3 || got.PlayTime != 35 || got.watchEpisodeLabel() != "第 3 集" {
		t.Fatal(got)
	}
	h.checkpoint(&b, 2, 12)
	if v.resume(0) != 12 {
		t.Fatal("rewatch did not refresh")
	}
	h.prepareRemoval([]string{"b+1"}).commit()
	if v.resume(0) != 76 || v.resume(2) != 0 {
		t.Fatal("removed progress is still displayed", v.positions)
	}
}

func TestReorderedResumeFavorite(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	row := libraryEntry{Source: "a", ID: "1", EpisodeLabel: "EP03", Index: 3, TotalEpisodes: 3, PlayTime: 76, SaveTime: 10, Title: "剧", Year: "2026"}
	c.historyProgress = indexProgress([]libraryEntry{row})
	d := searchResult{Source: "b", ID: "2", Year: "2026", Title: "剧", Episodes: []string{"three", "two"}, EpisodeTitles: []string{"第3集", "第2集"}}
	if got := c.sharedResume(nil, &d, libraryEntry{}); got.Index != 1 || got.PlayTime != 76 || got.TotalEpisodes != 2 {
		t.Fatal(got)
	}
	if c.historyProgress.series[seriesKey{"剧", "2026"}].Index != 3 {
		t.Fatal("modified cached provider index")
	}
	for _, labels := range [][]string{{"EP03", "第3集"}, {"S02E03", "S02E02"}, {"EP01", "EP02"}, {"EP03"}} {
		d.EpisodeTitles = labels
		if got := c.sharedResume(nil, &d, libraryEntry{}); got.Index != 0 {
			t.Fatal(labels, got)
		}
	}
}

func TestReorderedResumeBadge(t *testing.T) {
	row := libraryEntry{Source: "a", ID: "1", EpisodeLabel: "EP03", Index: 1, TotalEpisodes: 3, PlayTime: 76, SaveTime: 10, Title: "剧", Year: "2026"}
	h := indexProgress([]libraryEntry{row})
	favorite := row
	favorite.Source = "b"
	if h.favoriteIndex(row) != 3 || h.favoriteIndex(favorite) != 3 || row.watchLabel() != "第 3 集 / 3 集 · 01:16" {
		t.Fatal(h.favoriteIndex(row), h.favoriteIndex(favorite), row.watchLabel())
	}
	if h.series[seriesKey{"剧", "2026"}].Index != 1 {
		t.Fatal("display number changed playback route")
	}
}
