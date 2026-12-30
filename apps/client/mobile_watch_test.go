package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestWatchCardAndHistoryRoutes(t *testing.T) {
	a := &app{router: ui.NewRouter("/search"), mobileConfig: ui.NewSignal(androidHomeConfig{}), fullscreen: ui.NewSignal(false)}
	item := searchResult{Source: "tv", ID: "a/1", Title: "山海", Year: "2026", EpisodeTitles: []string{"预告", "正片"}}
	tt := newTestUI(t, func() { a.resultCard(item) }, 390, 844)
	defer tt.Close()
	if err := tt.Click("山海 2026"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	if loc := a.router.Location(); !strings.HasPrefix(loc, "/play/tv/a%2F1?") || !strings.Contains(loc, "resume=1") || strings.Contains(loc, "episodeLabel") {
		t.Fatal(loc)
	}
	a.androidBack()
	a.openHistoryEntry(libraryEntry{Source: "tv", ID: "1", Index: 4, PlayTime: 74})
	if loc := a.router.Location(); !strings.HasPrefix(loc, "/play/tv/1/3?position=74") || strings.Contains(loc, "resume=1") {
		t.Fatal(loc)
	}
	a.androidBack()
	if a.router.Path() != "/search" {
		t.Fatal(a.router.Location())
	}
}

func TestWatchSourceIdentityAndSpeed(t *testing.T) {
	target := searchResult{Title: "山海", Year: "2026", DoubanID: 3}
	fast := searchResult{Source: "fast", ID: "2", Title: "山海", Year: "2026"}
	slow := fast
	slow.Source = "slow"
	speeds := sourceSpeeds{"fast": {Start: time.Millisecond, Updated: time.Now()}}
	got, ok := speeds.watchSource([]searchResult{slow, fast}, target)
	if !ok || got.Source != "fast" {
		t.Fatal(got)
	}
	wrongYear, wrongID, season := fast, fast, fast
	wrongYear.Year = "2025"
	wrongID.DoubanID = 4
	season.Title += "第二季"
	if _, ok := speeds.watchSource([]searchResult{wrongYear, wrongID, season}, target); ok {
		t.Fatal("autoplay on ambiguous match")
	}
}

func TestCatalogKeepsUnverifiedBackupUntilDetail(t *testing.T) {
	for _, year := range []string{"2026", "2024", ""} {
		t.Run("year"+year, func(t *testing.T) {
			var searches atomic.Int32
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/api/search/ws" {
					searches.Add(1)
					resp := updateResponse(200, "data: {\"type\":\"complete\"}\n\n")
					resp.Header.Set("Content-Type", "text/event-stream")
					return resp, nil
				}
				switch req.URL.Query().Get("source") {
				case "a":
					time.Sleep(10 * time.Millisecond)
					return updateResponse(500, ""), nil
				case "b":
					return updateResponse(200, `{"title":"剧","year":"`+year+`","episodes":["https://cdn.example/1","https://cdn.example/2"]}`), nil
				default:
					t.Error("unrelated candidate")
					return updateResponse(404, ""), nil
				}
			})
			c := h.client
			sparse := recoveryItem("b")
			sparse.Year = ""
			conflict := recoveryItem("c")
			conflict.Year = "2024"
			c.catalogMatches = []searchResult{h.original, sparse, conflict}
			c.catalogPicked = detailPath("a", "1")
			c.catalogPickedAt = time.Now().Add(-time.Minute)
			if len(c.catalogBackups(h.original)) != 0 {
				t.Fatal("expired unverified candidate")
			}
			c.catalogPickedAt = time.Now()
			if len(c.catalogBackups(recoveryItem("other"))) != 1 {
				t.Fatal("unexpected unrelated handoff")
			}
			h.seed = c.catalogBackups(h.original)
			if len(h.seed) != 1 || h.seed[0].Source != "b" {
				t.Fatal(h.seed)
			}
			h.start(false)
			h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
			if year == "2026" {
				if searches.Load() != 0 || h.view.media != "https://cdn.example/2" || h.position != 76 {
					t.Fatal(searches.Load(), h.view, h.position)
				}
			} else if !h.view.failed {
				t.Fatal("played an unverified backup")
			}
			if !c.speeds["a"].Failed || c.speeds["b"].Failed {
				t.Fatal(c.speeds)
			}
		})
	}
}

func TestWatchSourceAvoidsUnavailablePlaylist(t *testing.T) {
	ready, lazy := recoveryItem("a"), recoveryItem("b")
	ready.Episodes = []string{"one"}
	speeds := sourceSpeeds{"a": {Updated: time.Now(), Failed: true}}
	if got, ok := speeds.watchSource([]searchResult{ready, lazy}, ready); !ok || got.Source != "b" {
		t.Fatal(got)
	}
	if got, ok := speeds.watchSource([]searchResult{ready}, ready); !ok || got.Source != "a" {
		t.Fatal(got)
	}
	for _, err := range []error{&apiError{Status: 500, Message: "该源无可用分集"}, &apiError{Status: 401}, spiderIssue("busy"), errNoPlayableEpisodes} {
		if sourceUnavailable(err) {
			t.Fatal(err)
		}
	}
}

func TestWatchFirstEpisodeAfterResume(t *testing.T) {
	a := &app{router: ui.NewRouter("/search"), fullscreen: ui.NewSignal(false)}
	d := recoveryItem("a")
	d.ID = "a/1"
	mounts, cleanups := 0, 0
	tt := newTestUI(t, func() {
		a.router.View(func(r *ui.Route) {
			if r.Match("/play/{source}/{id}/{index}") || r.Match("/play/{source}/{id}") {
				a.androidPlaybackWhileVisible(r.Path(), func() {
					if r.Param("id") != d.ID {
						t.Error(r.Param("id"))
					}
					mounts++
					ui.OnCleanup(func() { cleanups++ })
				})
			}
		})
	}, 390, 844)
	defer tt.Close()
	a.router.Push(watchPath(d, false))
	tt.Advance(time.Second)
	a.router.Replace(playResultPath(d, 0, 0))
	tt.Advance(time.Second)
	if mounts != 2 || cleanups != 1 {
		t.Fatal(mounts, cleanups)
	}
	a.androidBack()
	tt.Advance(time.Second)
	if cleanups != 2 || a.router.Path() != "/search" {
		t.Fatal(cleanups, a.router.Path())
	}
}

func TestWatchCancelOnBack(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var canceled atomic.Int32
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			<-req.Context().Done()
			canceled.Add(1)
			return nil, req.Context().Err()
		})
		h.watch = &watchResume{}
		h.start(false)
		synctest.Wait()
		h.close()
		synctest.Wait()
		if canceled.Load() != 2 || len(h.updates) != 0 {
			t.Fatal(canceled.Load(), len(h.updates))
		}
	})
}

func TestWatchManualSourceLongPress(t *testing.T) {
	a := &app{router: ui.NewRouter("/search"), api: newAPIClient("https://site.example", ""), mobileConfig: ui.NewSignal(androidHomeConfig{})}
	choices := []searchResult{recoveryItem("a"), recoveryItem("b")}
	tt := newTestUI(t, func() { a.cardActions(); a.mobileGroupResults(aggregateSearchGroups(choices)) }, 390, 844)
	defer tt.Close()
	rect, ok := tt.Find("剧 2026 · 2 个片源")
	if !ok {
		t.Fatal(tt.Texts())
	}
	p := ui.Point{X: rect.X + 20, Y: rect.Y + 30}
	tt.FingerDown(p)
	tt.Advance(time.Second)
	tt.FingerUp(p)
	tt.Advance(time.Second)
	if err := tt.Click("选择片源"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	tt.Advance(time.Second)
	if err := tt.Click("b"); err != nil || a.router.Location() != watchPath(choices[1], true) {
		t.Fatal(err, a.router.Location(), tt.Texts())
	}
	a.androidBack()
	if a.router.Path() != "/search" {
		t.Fatal(a.router.Location())
	}
}

func TestWatchInlineEpisodes(t *testing.T) {
	d := recoveryItem("a")
	d.Episodes = make([]string, 80)
	v := newEpisodeView(&d, 55)
	v.hidden.Set(map[int]bool{56: true})
	selected := -1
	all := false
	tt := newTestUI(t, func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			watchEpisodes(&d, 55, androidWatchChoices{episodes: v, selectEpisode: func(i int) { selected = i }}, func() { all = true })
		})
	}, 320, 640)
	defer tt.Close()
	tt.Advance(time.Second)
	if _, ok := tt.Find("第 57 集"); ok {
		t.Fatal("filtered episode visible")
	}
	if _, ok := tt.Find("正在播放 第 56 集"); !ok {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("第 58 集"); err != nil || selected != 57 {
		r, _ := tt.Find("第 58 集")
		t.Fatal(err, selected, r)
	}
	if err := tt.Click("全部选集"); err != nil || !all {
		t.Fatal(err)
	}
}

func TestWatchLongSeriesAndInlinePicker(t *testing.T) {
	d := recoveryItem("a")
	d.Episodes = make([]string, 1200)
	const index = 997
	v := newEpisodeView(&d, index)
	a := &app{fullscreen: ui.NewSignal(false), router: ui.NewRouter("/search")}
	a.router.Push(watchPath(d, false))
	open := ui.NewSignal(false)
	choice := androidWatchChoices{episodes: v, selectEpisode: func(int) {}}
	tt := newTestUI(t, func() {
		a.androidPlaybackBackShortcut(open)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.androidVideoFrame().Label("视频")
			ui.Show(func() bool { return !open.Get() }, func() { watchEpisodes(&d, index, choice, func() { open.Set(true) }) })
			a.androidWatchPicker(&d, index, open, ui.NewSignal(false), choice)
		})
	}, 390, 844)
	defer tt.Close()
	tt.Advance(time.Second)
	if r, ok := tt.Find("正在播放 第 998 集"); !ok || r.X < 150 || r.X > 190 {
		t.Fatal("resume offscreen", r)
	}
	if _, ok := tt.Find("第 1 集"); ok {
		t.Fatal("distant episodes mounted")
	}
	if err := tt.Click("全部选集"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	frame, _ := tt.Find("视频")
	if box, ok := tt.Find("播放来源与分集"); !ok || box.Y < frame.H-1 || box.H <= 0 {
		t.Fatal("picker covers video", frame, box)
	}
	tt.Key(0, ui.KeyEscape)
	tt.Advance(time.Second)
	if open.Get() || a.router.Location() != watchPath(d, false) {
		t.Fatal("back left playback")
	}
}

func TestWatchSummaryExpansion(t *testing.T) {
	d := searchResult{Desc: strings.Repeat("跨越海峡，重返故乡。", 12)}
	expanded := ui.NewSignal(false)
	info := doubanInfo{Directors: []doubanPerson{{Name: "林海"}}}
	tt := newTestUI(t, func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			watchSummary(&d, info, expanded)
			ui.Text("选集")
		})
	}, 360, 800)
	defer tt.Close()
	before, ok := tt.Find("选集")
	summary, visible := tt.Find(d.Desc)
	if !ok || !visible || before.Y > 68 || tt.HasText("林海") {
		t.Fatal("summary not clamped", before)
	}
	if err := tt.Click("切换简介"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	// Font metrics vary by platform. Check the actual description, not the height of the credits.
	full, visible := tt.Find(d.Desc)
	if after, ok := tt.Find("选集"); !ok || !visible || !expanded.Peek() || full.H <= summary.H || after.Y <= before.Y || !tt.HasText("林海") {
		t.Fatal(before, after, tt.Texts())
	}
}

func TestWatchCreditsAndRecommendations(t *testing.T) {
	var source cmsVideo
	if err := json.Unmarshal([]byte(`{"vod_name":"山海","vod_area":"中国大陆","vod_actor":["小周","阿林"],"vod_director":"刘青、顾海"}`), &source); err != nil {
		t.Fatal(err)
	}
	item := source.result(cmsSite{Key: "tv"})
	info := watchMetadata(&item, doubanInfo{})
	if len(info.Directors) != 2 || len(info.Actors) != 2 || len(info.Countries) != 1 {
		t.Fatal(info)
	}
	if err := json.Unmarshal([]byte(`{"actors":[{"name":"小周","pic":{"normal":"https://image.example/a.jpg"},"roles":["阿文"]},{"name":"阿林","avatar":"https://image.example/b.jpg"}]}`), &info); err != nil || info.Actors[0].Role != "阿文" || info.Actors[1].Photo == "" {
		t.Fatal(err, info)
	}
	rows := []recommendation{{Title: item.Title, Poster: "https://image.example/poster.jpg"}, {Title: "缺图"}}
	for _, title := range []string{"风", "风", "雨", "雪", "云", "涛", "林", "路", "家", "水", "河"} {
		rows = append(rows, recommendation{Title: title, Poster: "https://image.example/poster.jpg"})
	}
	if shelf := relatedPosters(&item, rows); len(shelf) != 9 || shelf[0].Title != "风" || shelf[8].Title != "水" {
		t.Fatal(shelf)
	}
}

func TestWatchResumeParallel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var lookups, plays atomic.Int32
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == "/api/tvbox/play" {
				plays.Add(1)
				if req.URL.Query().Get("episodeIndex") != "1" {
					t.Error("resolved the wrong episode")
				}
				return updateResponse(200, `{"url":"https://cdn.example/a"}`), nil
			}
			time.Sleep(200 * time.Millisecond)
			switch req.URL.Path {
			case playRecordsPath:
				return updateResponse(200, `{"a+1":{"index":2,"play_time":38,"save_time":1}}`), nil
			case "/api/source-detail":
				lookups.Add(1)
				return updateResponse(200, `{"source":"a","id":"1","title":"剧","year":"2026","episodes":["/api/tvbox/play?key=tvbox%3Aa&sourceId=1&episodeIndex=0","/api/tvbox/play?key=tvbox%3Aa&sourceId=1&episodeIndex=1"]}`), nil
			}
			t.Error(req.URL.Path)
			return updateResponse(404, ""), nil
		})
		h.watch = &watchResume{}
		start := time.Now()
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
		if time.Since(start) != 200*time.Millisecond || lookups.Load() != 1 || plays.Load() != 1 || h.index != 1 || h.position != 38 || h.view.media != "https://cdn.example/a" {
			t.Fatal(time.Since(start), lookups.Load(), plays.Load(), h.index, h.position, h.view)
		}
	})
}

func TestWatchSingleEpisodeOverlapsHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var resolves atomic.Int32
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			switch req.URL.Path {
			case playRecordsPath:
				time.Sleep(350 * time.Millisecond)
				return updateResponse(200, `{"a+1":{"index":1,"play_time":83,"save_time":1}}`), nil
			case "/api/source-detail":
				time.Sleep(100 * time.Millisecond)
				return updateResponse(200, `{"title":"剧","episodes":["/api/tvbox/play?key=tvbox%3Aa&sourceId=1&episodeIndex=0"]}`), nil
			case "/api/tvbox/play":
				resolves.Add(1)
				time.Sleep(200 * time.Millisecond)
				return updateResponse(200, `{"url":"https://cdn.example/movie"}`), nil
			}
			t.Error(req.URL)
			return updateResponse(404, ""), nil
		})
		h.watch = &watchResume{}
		start := time.Now()
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
		if time.Since(start) != 350*time.Millisecond || resolves.Load() != 1 || h.position != 83 || h.view.media != "https://cdn.example/movie" {
			t.Fatal(time.Since(start), resolves.Load(), h.position, h.view)
		}
	})
}

func TestWatchBlockedHistoryCannotDelayOrRestartMovie(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == playRecordsPath {
				time.Sleep(2 * time.Second)
				return updateResponse(200, `{"a+1":{"index":1,"play_time":83,"save_time":1}}`), nil
			}
			return updateResponse(200, `{"title":"剧","episodes":["https://cdn.example/movie"]}`), nil
		})
		h.watch = &watchResume{}
		start := time.Now()
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
		if time.Since(start) != 450*time.Millisecond || h.view.media != "https://cdn.example/movie" {
			t.Fatal(time.Since(start), h.view)
		}
		g := h.generation
		time.Sleep(2 * time.Second)
		for len(h.updates) > 0 {
			(<-h.updates)()
		}
		if h.generation != g || h.position != 0 {
			t.Fatal("late seek", h.generation, h.position)
		}
	})
}

func TestWatchPositionSurvivesPanel(t *testing.T) {
	d := recoveryItem("a")
	d.Episodes = make([]string, 120)
	d.Desc = strings.Repeat("归途漫长，山海相逢。", 32)
	v := newEpisodeView(&d, 40)
	a := &app{fullscreen: ui.NewSignal(false)}
	picking := ui.NewSignal(false)
	facts := ui.NewSignalFunc(watchFacts{}, nil)
	tt := newTestUI(t, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(func() bool { return !picking.Get() && !a.fullscreen.Get() }, func() {
				a.watchInfo(&d, 40, androidWatchChoices{episodes: v}, func() { picking.Set(true) }, func() {}, facts)
			})
		})
	}, 360, 400)
	defer tt.Close()
	tt.Advance(time.Second)
	if err := tt.Click("切换简介"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	v.watch.body.ScrollTo(0, 90)
	v.watch.strip.ScrollTo(3500, 0)
	tt.Advance(time.Second)
	for _, hidden := range []*ui.Signal[bool]{picking, a.fullscreen} {
		hidden.Set(true)
		tt.Advance(time.Second)
		hidden.Set(false)
		tt.Advance(time.Second)
		if !v.watch.expanded.Peek() || v.watch.body.Y() != 90 || v.watch.strip.X() != 3500 {
			t.Fatal(v.watch.expanded.Peek(), v.watch.body.Y(), v.watch.strip.X())
		}
	}
}

func TestWatchFavoriteSnapshot(t *testing.T) {
	client := newAPIClient("https://site.example", "")
	d := recoveryItem("a")
	client.lastFavorite = favoriteSnapshot{"a+1", true, time.Now()}
	if saved, ok := client.watchFavoriteStatus(&d, true); !saved || !ok {
		t.Fatal("missed current title")
	}
	if _, ok := client.watchFavoriteStatus(&d, false); ok {
		t.Fatal("non-player snapshot")
	}
	other := recoveryItem("b")
	if _, ok := client.watchFavoriteStatus(&other, true); ok {
		t.Fatal("other source")
	}
	client.lastFavorite.at = time.Now().Add(-time.Minute)
	if _, ok := client.watchFavoriteStatus(&d, true); ok {
		t.Fatal("expired")
	}
}

func TestWatchNamesLoadedOnlyForPicker(t *testing.T) {
	c := newAPIClient("https://site.example", "")
	a := &app{api: c, win: &mygo.Window{}, store: &deviceStore{dir: t.TempDir()}, username: ui.NewSignal("viewer"), mobileConfig: ui.NewSignal(androidHomeConfig{})}
	d := recoveryItem("a")
	d.Episodes = []string{"one", "two"}
	p := a.store.loadSettings()
	key := episodeNameKey(&d, p, phoneCorrection{}, p.autoComments(a.mobileConfig.Peek()))
	var first, next *phoneEpisodeView
	tt := newTestUI(t, func() {
		first = a.phoneEpisodes(&d, 0, true)
		c.episodeNames = episodeNameCache{key: key, names: map[int]string{1: "归途"}, saved: time.Now()}
		next = a.phoneEpisodes(&d, 1, true)
	}, 390, 844)
	defer tt.Close()
	if first.requestNames == nil || first.requestNames.Peek() || len(first.names.Peek()) > 0 {
		t.Fatal("metadata requested on entry")
	}
	if next.names.Peek()[1] != "归途" {
		t.Fatal("cached names missing")
	}
	next.requestNames.Set(true)
	tt.Advance(time.Second)
	if next.names.Peek()[1] != "归途" {
		t.Fatal("picker lost cached names")
	}
	if key == episodeNameKey(&d, p, phoneCorrection{Season: 2}, p.autoComments(a.mobileConfig.Peek())) {
		t.Fatal("ignored season correction")
	}
}

func TestWatchSlowCloudAndFilter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
			if req.URL.Path == playRecordsPath {
				<-req.Context().Done()
				return nil, req.Context().Err()
			}
			return updateResponse(200, `{"title":"剧","episodes":["https://cdn.example/preview","https://cdn.example/main"],"episodes_titles":["预告","第一集"]}`), nil
		})
		h.watch = &watchResume{filter: episodeFilter{Rules: []episodeRule{{Keyword: "预告", Enabled: true}}}}
		start := time.Now()
		h.start(false)
		h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
		if time.Since(start) > 500*time.Millisecond || h.index != 1 || h.position != 0 || h.view.media != "https://cdn.example/main" {
			t.Fatal(time.Since(start), h.index, h.position, h.view)
		}
	})
}

func TestWatchPendingLocalProgress(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/source-detail" {
			t.Error(req.URL.Path)
		}
		return playable("a"), nil
	})
	history := newEpisodeHistory(nil, "site", "user")
	item := h.original
	item.Episodes = make([]string, 2)
	history.checkpoint(&item, 1, 45)
	h.watch = &watchResume{history: history}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.index != 1 || h.position != 45 || h.view.media != "https://cdn.example/a" {
		t.Fatal(h.index, h.position, h.view)
	}
}

func TestWatchResumeUnsafeEarlyBackup(t *testing.T) {
	for _, mode := range []string{"shifted", "trailer", "tvbox"} {
		shifted := mode != "trailer"
		synctest.Test(t, func(t *testing.T) {
			h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == playRecordsPath {
					return updateResponse(200, `{}`), nil
				}
				if mode == "tvbox" && req.URL.Path == "/api/tvbox/play" {
					select {
					case <-time.After(androidHedgeAfter + 250*time.Millisecond):
						return updateResponse(200, `{"url":"https://cdn.example/one"}`), nil
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
				}
				if req.URL.Path != "/api/source-detail" {
					t.Error(req.URL.Path)
					return updateResponse(404, ""), nil
				}
				if req.URL.Query().Get("source") == "a" {
					if mode == "tvbox" {
						return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/preview","/api/tvbox/play?key=tvbox%3Aa&sourceId=1&episodeIndex=1","https://cdn.example/two"],"episodes_titles":["预告","",""]}`), nil
					}
					select {
					case <-time.After(androidHedgeAfter + 250*time.Millisecond):
					case <-req.Context().Done():
						return nil, req.Context().Err()
					}
					return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/preview","https://cdn.example/one","https://cdn.example/two"],"episodes_titles":["预告","",""]}`), nil
				}
				if shifted {
					return playable("wrong-second"), nil
				}
				return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/trailer"],"episodes_titles":["预告片"]}`), nil
			})
			h.seed = []searchResult{recoveryItem("b")}
			history := newEpisodeHistory(nil, "site", "viewer")
			var seek int64
			if shifted {
				seek = 76
				d := h.original
				d.Episodes = []string{"p", "one", "two"}
				d.EpisodeTitles = []string{"预告", "", ""}
				history.checkpoint(&d, 1, seek)
			}
			h.watch = &watchResume{history: history}
			h.start(false)
			h.searched = true
			h.until(t, 2*time.Second, func() bool { return h.view.detail != nil || h.view.failed })
			if h.view.media != "https://cdn.example/one" || h.index != 1 || h.position != seek {
				t.Errorf("mode=%s got %s slot=%d seek=%d", mode, h.view.media, h.index, h.position)
			}
		})
	}
}

func TestWatchResumeRacingDetails(t *testing.T) {
	for _, winner := range []string{"a", "b"} {
		for _, mode := range []string{"first", "finished", "filtered", "resume"} {
			synctest.Test(t, func(t *testing.T) {
				var calls atomic.Int32
				h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
					if req.URL.Path == playRecordsPath {
						if mode == "finished" {
							return updateResponse(200, `{"a+1":{"index":3,"episode_label":"EP01","play_time":90,"total_time":90,"save_time":1}}`), nil
						}
						if mode == "resume" || mode == "filtered" {
							return updateResponse(200, `{"a+1":{"index":1,"episode_label":"EP01","play_time":76,"total_time":90,"save_time":1}}`), nil
						}
						return updateResponse(200, `{}`), nil
					}
					source := req.URL.Query().Get("source")
					if req.URL.Path != "/api/source-detail" {
						t.Error(req.URL.Path)
						return updateResponse(404, ""), nil
					}
					calls.Add(1)
					if source != winner {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					if source == "a" {
						time.Sleep(androidHedgeAfter)
					}
					time.Sleep(50 * time.Millisecond)
					return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/preview","https://cdn.example/two","https://cdn.example/one"],"episodes_titles":["预告","第2集","第1集"]}`), nil
				})
				h.seed = []searchResult{recoveryItem("b")}
				h.watch = &watchResume{}
				if mode == "filtered" {
					h.watch.filter = episodeFilter{Rules: []episodeRule{{Keyword: "第1集", Enabled: true}}}
				}
				start := time.Now()
				h.start(false)
				h.until(t, 2*time.Second, func() bool { return h.view.detail != nil || h.view.failed })
				slot, media := 2, "one"
				if mode == "finished" || mode == "filtered" {
					slot, media = 1, "two"
				}
				var seek int64
				if mode == "resume" {
					seek = 76
				}
				if h.view.detail == nil || h.view.detail.Source != winner || h.index != slot || h.position != seek || h.view.media != "https://cdn.example/"+media || calls.Load() != 2 || time.Since(start) != androidHedgeAfter+50*time.Millisecond {
					t.Errorf("winner %s mode=%s got %s slot %d seek %d calls %d elapsed %s", winner, mode, h.view.media, h.index, h.position, calls.Load(), time.Since(start))
				}
			})
		}
	}
}

func TestWatchResumeRejectsShiftedCloudHint(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/source-detail" {
			t.Error(req.URL.Path)
		}
		return playable("two"), nil
	})
	history := newEpisodeHistory(nil, "site", "viewer")
	a, b := h.original, recoveryItem("b")
	a.Episodes = []string{"one", "two"}
	b.Episodes = []string{"preview", "one", "two"}
	b.EpisodeTitles = []string{"预告", "", ""}
	now := time.Now().UnixMilli()
	history.record(&a, playRecord{Index: 2, PlayTime: 76, SaveTime: now - 1000}, true)
	other := libraryEntry{Source: b.Source, ID: b.ID, playRecord: playRecord{Title: b.Title, Year: b.Year, Index: 2, PlayTime: 9, SaveTime: now}}
	history.record(&b, other.playRecord, false)
	h.client.historyProgress = indexProgress([]libraryEntry{other})
	h.watch = &watchResume{history: history}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.view.media != "https://cdn.example/two" || h.position != 76 || h.index != 1 {
		t.Fatal(h.view.media, h.position, h.index)
	}
}

func TestWatchResumeMainAfterExtra(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/source-detail" {
			t.Error(req.URL.Path)
		}
		return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/preview","https://cdn.example/one","https://cdn.example/two"],"episodes_titles":["预告","第1集","第2集"]}`), nil
	})
	history := newEpisodeHistory(nil, "site", "user")
	item := h.original
	item.Episodes = make([]string, 3)
	item.EpisodeTitles = []string{"预告", "第1集", "第2集"}
	now := time.Now().UnixMilli()
	history.record(&item, playRecord{Index: 3, PlayTime: 76, TotalTime: 120, SaveTime: now - 1000}, true)
	history.record(&item, playRecord{Index: 1, PlayTime: 9, TotalTime: 30, SaveTime: now}, true)
	h.watch = &watchResume{history: history}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.index != 2 || h.position != 76 || h.view.media != "https://cdn.example/two" {
		t.Fatal(h.index, h.position, h.view)
	}
}

func TestWatchResumeSkipsPreviewWithoutFilter(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/source-detail" {
			t.Error(req.URL.Path)
		}
		return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/extras","https://cdn.example/two","https://cdn.example/preview","https://cdn.example/one"],"episodes_titles":["花絮","第2集","第2集预告","第1集"]}`), nil
	})
	history := newEpisodeHistory(nil, "site", "user")
	item := h.original
	item.Episodes = make([]string, 2)
	item.EpisodeTitles = []string{"EP01", "EP02"}
	now := time.Now().UnixMilli()
	history.record(&item, playRecord{Index: 2, PlayTime: 45, TotalTime: 90, SaveTime: now - 1000}, true)
	history.record(&item, playRecord{Index: 1, PlayTime: 90, TotalTime: 90, SaveTime: now}, true)
	h.watch = &watchResume{history: history}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.index != 1 || h.position != 45 || h.view.media != "https://cdn.example/two" {
		t.Fatal(h.index, h.position, h.view)
	}
}

func TestWatchResumeNextDescendingEpisode(t *testing.T) {
	h := newRecoveryHarness(t, func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/source-detail" {
			t.Error(req.URL.Path)
		}
		return updateResponse(200, `{"title":"剧","year":"2026","episodes":["https://cdn.example/three","https://cdn.example/two","https://cdn.example/one"],"episodes_titles":["第3集","第2集","第1集"]}`), nil
	})
	history := newEpisodeHistory(nil, "site", "user")
	item := h.original
	item.Episodes = make([]string, 3)
	item.EpisodeTitles = []string{"第3集", "第2集", "第1集"}
	now := time.Now().UnixMilli()
	history.record(&item, playRecord{Index: 2, PlayTime: 45, TotalTime: 90, SaveTime: now - 1000}, true)
	history.record(&item, playRecord{Index: 3, PlayTime: 90, TotalTime: 90, SaveTime: now}, true)
	h.watch = &watchResume{history: history}
	h.start(false)
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.index != 1 || h.position != 45 || h.view.media != "https://cdn.example/two" {
		t.Fatal(h.index, h.position, h.view)
	}
}
