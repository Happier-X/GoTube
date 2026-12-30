package main

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const longFixture = "一段很长的影片标题，用于检查截断"

func capturePhone(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	if dir := os.Getenv("MYGO_PHONE_CAPTURE"); dir != "" {
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPhoneComparison(t *testing.T) {
	for _, width := range []int{320, 390} {
		height := 700
		if width == 390 {
			height = 844
		}
		for _, dark := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d-%t", width, dark), func(t *testing.T) {
				d := &searchResult{Episodes: make([]string, 112)}
				selected := -1
				var query func() string
				episodeView := newEpisodeView(d, 102)
				episodeView.names.Set(map[int]string{102: longFixture})
				tt := newTestUI(t, func() {
					if dark {
						ui.Current().SetTheme(ui.DarkTheme())
					} else {
						ui.Current().SetTheme(ui.LightTheme())
					}
					ui.Column().Style(pageStyle, s.Gap(8), s.Padding(16)).Children(func() {
						ui.Box().Style(s.Height(68))
						q := discoverFilters("anime")
						query = func() string { return q().Get("label") }
						mobileGrid([]phoneBadges{{rating: "8.5", style: "flag"}, {episodes: 112, source: "超长测试来源名称", year: "2025"}, {episodes: 112, source: "超长测试来源名称", year: "2025"}}, 8, func(b phoneBadges) { b.card(longFixture, "", "", 2.0/3, -1, func() {}) })
						ui.Column().Style(s.Width(s.Fill), s.Height(300), s.Gap(6)).Children(func() {
							episodeView.render(d, 102, func(i int) { selected = i }, true)
						})
					})
				}, float32(width), float32(height))
				defer tt.Close()
				click := func(s string) {
					t.Helper()
					if err := tt.Click(s); err != nil {
						t.Fatal(s, err, tt.Texts())
					}
					tt.Advance(time.Second)
				}
				tt.Advance(time.Second)
				capturePhone(t, tt, t.Name()[len("TestPhoneComparison/"):])
				cur, ok := tt.Find("正在播放 第 103 集 " + longFixture)
				if !ok || cur.Y < 0 || cur.Y+cur.H > float32(height) {
					t.Fatal(cur, ok)
				}
				if !tt.HasText("25年") || !tt.HasText("共112集") {
					t.Fatal(tt.Texts())
				}
				click("类型")
				anchor, _ := tt.Find("类型")
				popup, ok := tt.Find("类型筛选项")
				t.Logf("anchor %v popup %v current %v", anchor, popup, cur)
				if !ok || popup.X < 15 || popup.X+popup.W > float32(width-15) || popup.W != min(300, float32(width-32)) || popup.Y != anchor.Y+anchor.H {
					t.Fatalf("off anchor %v", popup)
				}
				capturePhone(t, tt, fmt.Sprintf("filter-%d-%t", width, dark))
				click("治愈")
				if query() != "治愈" {
					t.Fatal(query())
				}
				click("地区")
				tt.Key(0, ui.KeyEscape)
				tt.Advance(time.Second)
				if _, ok := tt.Find("地区筛选项"); ok || query() != "治愈" {
					t.Fatal("back changed selection")
				}
				// The filter strip scrolls horizontally when fallback fonts
				// make the last button extend past the viewport.
				tt.Scroll(ui.Point{X: anchor.X + anchor.W/2, Y: anchor.Y + anchor.H/2}, 100, 0)
				tt.Advance(time.Second)
				if reset, found := tt.Find("重置"); !found || reset.X < 16 || reset.X+reset.W > float32(width-16)+1 {
					t.Fatalf("reset outside filter strip after scrolling: %v", reset)
				}
				click("重置")
				if query() != "all" {
					t.Fatal(query())
				}
				click("网格")
				click("倒序")
				if rect, ok := tt.Find("第 112 集"); !ok || rect.W != 48 || rect.H != 40 {
					t.Fatal(rect)
				}
				click("第 112 集")
				if selected != 111 {
					t.Fatal(selected)
				}
				click("51-100")
				click("第 100 集")
				if selected != 99 {
					t.Fatal(selected)
				}
				click("定位当前集")
				if _, ok := tt.Find("正在播放 第 103 集"); !ok {
					t.Fatal("did not refocus")
				}

			})
		}
	}
}

func TestPhoneMetadata(t *testing.T) {
	c := newAPIClient("https://site.example", "")
	var calls []string
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls = append(calls, r.URL.RequestURI())
		switch r.URL.Path {
		case "/api/tmdb-details":
			return updateResponse(200, `{"tmdbId":"tv:9","backdrop":"https://image.example/bg.jpg"}`), nil
		case "/api/tmdb/episodes":
			return updateResponse(200, `{"episodes":[{"episode_number":3,"name":"重逢"},{"episode_number":1,"name":"第1集"}]}`), nil
		case "/api/danmaku/search":
			return updateResponse(200, `{"animes":[{"animeId":18,"animeTitle":"剧 第2季"}]}`), nil
		case "/api/danmaku/episodes":
			return updateResponse(200, `{"bangumi":{"episodes":[{"episodeTitle":"【站点】 第2话 晨光"},{"episodeTitle":"第1话 夜晚"}]}}`), nil
		}
		return updateResponse(404, "{}"), nil
	})
	d := &searchResult{Title: "剧 第2季", Episodes: []string{"1", "2", "3"}, EpisodeTitles: []string{"第1集", "第2集", "第3集"}}
	bg, n := c.episodeMetadata(context.Background(), d, settings{}, phoneCorrection{}, true, true)
	if bg == "" || n[2] != "重逢" || len(n) != 1 || len(calls) != 2 || calls[1] != "/api/tmdb/episodes?id=9&season=2" {
		t.Fatal(bg, n, calls)
	}
	d.TypeName = "动画"
	_, n = c.episodeMetadata(context.Background(), d, settings{}, phoneCorrection{}, true, true)
	if n[0] != "夜晚" || n[1] != "晨光" {
		t.Fatal(n)
	}
	calls = nil
	bg, n = c.episodeMetadata(context.Background(), d, settings{DisableBackdrop: true, DisableEpisodeTitles: true}, phoneCorrection{}, true, true)
	if len(calls) != 0 || len(n) != 0 || bg != "" {
		t.Fatal(calls, n, bg)
	}
	_, n = c.episodeMetadata(context.Background(), d, settings{DisableBackdrop: true}, phoneCorrection{ID: 5, Start: 2, Season: 4}, false, true)
	if n[1] != "重逢" || len(calls) != 1 || !strings.Contains(calls[0], "id=5&season=4") {
		t.Fatal(calls, n)
	}
	d.EpisodeTitles = []string{"s02e12", "S01E03", "OVA 1.5"}
	v := newEpisodeView(d, 0)
	if len(v.groups) != 3 || v.groups[0].label != "S01" || v.group.Peek() != 1 || v.groups[2].label != "其他" || compactEpisode(d, 2) != "OVA 1.5" || compactEpisode(d, 1) != "03" {
		t.Fatal(v.groups)
	}
	d.EpisodeTitles = []string{"第３話", "第２話", "第１話"}
	cache := episodeNameKey(d, settings{}, phoneCorrection{}, true)
	_, n = c.episodeMetadata(t.Context(), d, settings{}, phoneCorrection{}, true, true)
	if n[2] != "夜晚" || n[1] != "晨光" || n[0] != "" {
		t.Errorf("reversed anime names: %v", n)
	}
	d.EpisodeTitles = []string{"第１話", "第２話", "第３話"}
	if cache == episodeNameKey(d, settings{}, phoneCorrection{}, true) {
		t.Error("episode cache persisted across provider reorder")
	}
	d.TypeName = ""
	for _, titles := range [][]string{{"第3集", "第2集", "第1集"}, {"Ｓ０２Ｅ０３", "ｓ２ｅ０２", "S02E01"}, {"EP03", "EP02"}} {
		d.EpisodeTitles, d.Episodes = titles, d.Episodes[:len(titles)]
		_, n = c.episodeMetadata(t.Context(), d, settings{}, phoneCorrection{}, false, true)
		if n[0] != "重逢" || len(n) != 1 {
			t.Errorf("reversed TMDB names: %v %v", titles, n)
		}
		if titles[0] == "Ｓ０２Ｅ０３" && (groupEpisodes(d)[0].label != "S02" || compactEpisode(d, 0) != "03") {
			t.Error("full-width season group or number")
		}
	}
	d.EpisodeTitles = []string{"EP02", "EP01"}
	_, n = c.episodeMetadata(t.Context(), d, settings{}, phoneCorrection{ID: 5, Start: 3}, false, false)
	if n[1] != "重逢" || len(n) != 1 {
		t.Errorf("reversed manual offset: %v", n)
	}
}

func TestPhoneMetadataSeasonSlots(t *testing.T) {
	c := newAPIClient("https://site.example", "")
	var calls []string
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		season := r.URL.Query().Get("season")
		calls = append(calls, season)
		if r.URL.Path != "/api/tmdb/episodes" {
			t.Fatal(r.URL)
		}
		return updateResponse(200, fmt.Sprintf(`{"episodes":[{"episode_number":1,"name":"%[1]s-A"},{"episode_number":2,"name":"%[1]s-B"},{"episode_number":3,"name":"%[1]s-C"},{"episode_number":9,"name":"%[1]s-I"}]}`, season)), nil
	})
	for _, tc := range []struct {
		labels []string
		season int
		want   map[int]string
	}{
		{[]string{"第3集", "第1集"}, 1, map[int]string{0: "1-C", 1: "1-A"}},
		{[]string{"EP02", "EP09"}, 1, map[int]string{0: "1-B", 1: "1-I"}},
		{[]string{"预告", "第3集", "EP01"}, 1, map[int]string{1: "1-C", 2: "1-A"}},
		{[]string{"预告", "开篇", "花絮", "终章"}, 1, map[int]string{1: "1-A", 3: "1-B"}},
		{[]string{"EP2", "第２話", "第1集"}, 1, map[int]string{2: "1-A"}},
		{[]string{"Ｓ０２Ｅ０３", "S2E1"}, 0, map[int]string{0: "2-C", 1: "2-A"}},
		{[]string{"Ｓ０２Ｅ０３ 重逢", "S2E1：开场"}, 0, map[int]string{0: "2-C", 1: "2-A"}},
		{[]string{"第３話 重逢", "EP01 - 开场"}, 1, map[int]string{0: "1-C", 1: "1-A"}},
		{[]string{"EP2.5 特别篇", "EP3 正片"}, 1, map[int]string{1: "1-C"}},
		{[]string{"S01E01", "S02E01", "S01E02", "S02E03"}, 2, map[int]string{1: "2-A", 3: "2-C"}},
	} {
		calls = nil
		d := &searchResult{Title: "剧", Episodes: make([]string, len(tc.labels)), EpisodeTitles: tc.labels}
		_, names := c.episodeMetadata(t.Context(), d, settings{DisableBackdrop: true}, phoneCorrection{ID: 42, Season: tc.season}, false, false)
		if len(calls) != 1 || len(names) != len(tc.want) {
			t.Errorf("%v calls=%v names=%v", tc.labels, calls, names)
		}
		for i, name := range tc.want {
			if names[i] != name {
				t.Errorf("%v slot %d: got %q want %q", tc.labels, i, names[i], name)
			}
		}
	}
}

func TestPhoneCommentMatchEpisode(t *testing.T) {
	c := newAPIClient("https://site.example", "")
	var requested string
	var calls int
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/danmaku/match" || r.Method != http.MethodPost {
			t.Fatal(r.URL)
		}
		var body struct{ FileName string }
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		requested = body.FileName
		return updateResponse(200, `{"matches":[]}`), nil
	})
	for _, tc := range []struct {
		labels []string
		index  int
		want   string
	}{
		{[]string{"EP3", "EP2", "EP1"}, 0, "剧 第3集"},
		{[]string{"预告", "第１集：开场", "第２集"}, 1, "剧 第1集"},
		{[]string{"S01E03", "第二季第三集"}, 1, "剧 S02E03"},
		{[]string{"剧.2026.S03E04.1080p.mkv"}, 0, "剧 S03E04"},
		{[]string{"", ""}, 1, "剧 第2集"},
		{[]string{"高清"}, 0, "剧 第1集"},
		{[]string{"预告", "", "花絮", ""}, 3, "剧 第2集"},
		{[]string{"预告", "开篇", "花絮", "终章"}, 1, "剧 第1集"},
		{[]string{"第２集 预告", "第２集"}, 0, ""},
		{[]string{"EP02 上", "EP02 下"}, 1, ""},
		{[]string{"02 上.mp4", "02 下.mp4"}, 0, ""},
		{[]string{"02 至 03.mkv", "04 至 05.mkv"}, 1, ""},
		{[]string{"第１集－第２集", "第３集"}, 0, ""},
		{[]string{"1080P"}, 0, "剧 第1集"},
		{[]string{"上班日记", "下雨了"}, 1, "剧 第2集"},
		{[]string{"上", "下"}, 0, ""},
		{[]string{"剧.S02E01.Part1.mkv", "剧.S02E01.Part2.mkv"}, 1, ""},
		{[]string{"第1集-第2集", "第3集-第4集"}, 0, ""},
		{[]string{"EP3", "", "EP2"}, 1, ""},
		{[]string{"S01E02", "EP02", "S02E02"}, 1, ""},
		{[]string{"EP1", "第1集"}, 0, ""},
		{[]string{"花絮"}, 0, ""},
	} {
		d := &searchResult{Title: "剧", Episodes: make([]string, len(tc.labels)), EpisodeTitles: tc.labels}
		requested = ""
		calls = 0
		_, err := c.comments(t.Context(), commentMatchName(d, tc.index))
		if requested != tc.want || (tc.want == "" && (calls != 0 || err == nil)) {
			t.Errorf("%v slot %d sent %q in %d calls, want %q", tc.labels, tc.index, requested, calls, tc.want)
		}
	}
}

func TestPhoneCommentMatchResponse(t *testing.T) {
	for _, tc := range []struct {
		flags string
		want  bool
	}{
		{`"success":true,"isMatched":true,`, true},
		{"", true},
		{`"success":true,"isMatched":false,`, false},
		{`"success":false,"isMatched":true,`, false},
		{`"errorCode":-1,`, false},
	} {
		c := newAPIClient("https://site.example", "")
		fetched := false
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/danmaku/match":
				return updateResponse(200, `{`+tc.flags+`"matches":[{"episodeId":42}]}`), nil
			case "/api/danmaku/comment":
				fetched = true
				if r.URL.Query().Get("episodeId") != "42" {
					t.Fatal(r.URL)
				}
				return updateResponse(200, `{"comments":[{"p":"2.5,1","m":"后"},{"p":"1,1","m":"前"}]}`), nil
			case commentFilterPath:
				return updateResponse(200, `{"rules":[]}`), nil
			}
			t.Fatal(r.URL)
			return nil, nil
		})
		batch, err := c.comments(t.Context(), "剧 S02E03")
		if fetched != tc.want || (err == nil) != tc.want || tc.want && (len(batch.items) != 2 || batch.items[0].Text != "前") {
			t.Errorf("%s fetched=%t batch=%v err=%v", tc.flags, fetched, batch.items, err)
		}
	}
}

func TestPhoneMetadataTitleSeason(t *testing.T) {
	c := newAPIClient("https://site.example", "")
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/tmdb/episodes":
			return updateResponse(200, fmt.Sprintf(`{"episodes":[{"episode_number":2,"name":"季%s"}]}`, r.URL.Query().Get("season"))), nil
		case "/api/danmaku/search":
			return updateResponse(200, `{"animes":[{"animeId":18,"animeTitle":"剧 第二季"}]}`), nil
		case "/api/danmaku/episodes":
			return updateResponse(200, `{"bangumi":{"episodes":[{"episodeTitle":"S01E02 旧季"},{"episodeTitle":"S02E02 新季"}]}}`), nil
		}
		t.Fatal(r.URL)
		return nil, nil
	})
	d := &searchResult{Title: "剧 第二季", Episodes: []string{"a", "b"}, EpisodeTitles: []string{"EP2", "EP1"}}
	for _, tc := range []struct {
		cor  phoneCorrection
		want string
	}{
		{phoneCorrection{ID: 42}, "季2"},
		{phoneCorrection{ID: 42, Season: 3}, "季3"},
		{phoneCorrection{PreferDanmaku: true}, "S02E02 新季"},
	} {
		_, names := c.episodeMetadata(t.Context(), d, settings{DisableBackdrop: true}, tc.cor, true, false)
		if len(names) != 1 || names[0] != tc.want {
			t.Errorf("%+v got %v, want %q in first slot", tc.cor, names, tc.want)
		}
	}
	d.EpisodeTitles = []string{"S04E02", "S04E01"}
	if got := providerSeason(d); got != 4 {
		t.Fatalf("explicit episode season lost: %d", got)
	}
}

func TestPhoneMetadataDanmakuSeasons(t *testing.T) {
	c := newAPIClient("https://site.example", "")
	var titles []string
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/danmaku/search" {
			return updateResponse(200, `{"animes":[{"animeId":18,"animeTitle":"剧"}]}`), nil
		}
		if r.URL.Path != "/api/danmaku/episodes" {
			t.Fatal(r.URL)
		}
		var items []map[string]string
		for _, title := range titles {
			items = append(items, map[string]string{"episodeTitle": title})
		}
		body, _ := json.Marshal(items)
		return updateResponse(200, `{"bangumi":{"episodes":`+string(body)+`}}`), nil
	})
	for _, tc := range []struct {
		labels, names []string
		want          map[int]string
	}{
		{[]string{"S01E01", "S02E01"}, []string{"S02E01 第二季", "S01E01 第一季"}, map[int]string{0: "S01E01 第一季", 1: "S02E01 第二季"}},
		{[]string{"S01E01", "S02E01"}, []string{"第1集 无季度"}, map[int]string{}},
		{[]string{"EP2", "EP1"}, []string{"开场", "结尾"}, map[int]string{0: "结尾", 1: "开场"}},
		{[]string{"第1集", "第2集"}, []string{"第1话 正片", "第1话 特别篇", "第2话 结束"}, map[int]string{1: "结束"}},
		{[]string{"预告", "EP2", "EP1"}, []string{"第１話 开场", "第２話 结尾"}, map[int]string{1: "结尾", 2: "开场"}},
		{[]string{"EP2", "EP1"}, []string{"预告", "开场", "花絮", "结尾"}, map[int]string{0: "结尾", 1: "开场"}},
		{[]string{"预告", "开场", "花絮", "结尾"}, []string{"第1话 正片", "第2话 结束"}, map[int]string{1: "正片", 3: "结束"}},
		{[]string{"EP1", "EP2"}, []string{"第1集 预告", "第1集 开场", "第2集 结尾"}, map[int]string{0: "开场", 1: "结尾"}},
		{[]string{"EP1", "EP2"}, []string{"EP1.5 花絮", "第2集 结尾"}, map[int]string{1: "结尾"}},
		{[]string{"EP1", "EP2"}, []string{"第1集 上", "第2集 结尾"}, map[int]string{1: "结尾"}},
	} {
		titles = tc.names
		d := &searchResult{Title: "剧", Episodes: make([]string, len(tc.labels)), EpisodeTitles: tc.labels}
		_, names := c.episodeMetadata(t.Context(), d, settings{}, phoneCorrection{PreferDanmaku: true}, true, false)
		if len(names) != len(tc.want) {
			t.Errorf("%v: names %v, want %v", tc.labels, names, tc.want)
		}
		for i, want := range tc.want {
			if names[i] != want {
				t.Errorf("%v: slot %d got %q want %q", tc.labels, i, names[i], want)
			}
		}
	}
}

func TestPhoneCategoryTree(t *testing.T) {
	items := []catalogOption{{ID: "a", Name: "甲"}, {ID: "b", Name: "乙"}, {ID: "1", Name: "一", PID: "a"}, {ID: "2", Name: "二", PID: "b"}, {ID: "3", Name: "三", PID: "b"}}
	tree := phoneCategories(items, "3", true)
	if tree.parent != "b" || tree.selected != "3" {
		t.Fatal(tree)
	}
	chosen := ui.NewSignal(tree.selected)
	tt := newTestUI(t, func() { ui.Column().Style(pageStyle).Children(func() { tree.render(chosen) }) }, 320, 700)
	defer tt.Close()
	if tt.Click("甲") != nil || chosen.Peek() != "1" || tt.Click("乙") != nil || chosen.Peek() != "2" {
		t.Fatal(tt.Texts(), chosen.Peek())
	}
}

func TestEpisodeFilteringPreservesIndices(t *testing.T) {
	d := &searchResult{Episodes: make([]string, 6), EpisodeTitles: []string{"第1集", "预告", "花絮 3", "第4集", "", "预告"}}
	f := episodeFilter{Rules: []episodeRule{{"预告", false, true}, {`花絮 \d+`, true, true}, {"第4", false, false}}}
	hidden := f.hidden(d)
	if len(hidden) != 3 || nextVisible(0, 6, hidden) != 3 || nextVisible(4, 6, hidden) != 6 {
		t.Fatal(hidden)
	}
	f.Reverse = true
	if h := f.hidden(d); !h[0] || h[1] || h[4] {
		t.Fatal(h)
	}
	d.short = true
	if len(f.hidden(d)) != 0 {
		t.Fatal("short drama uses its own navigation")
	}
}

func TestPhoneProgressIsolation(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	h := newEpisodeHistory(store, "site", "alice")
	d := searchResult{Source: "a", Title: "同名", Year: "2025", Episodes: make([]string, 3)}
	key := progressIdentity(&d)
	first := h.checkpoint(&d, 1, 13)
	second := h.checkpoint(&d, 2, 35)
	if first() != nil || second() != nil {
		t.Fatal("checkpoint")
	}
	d.Source = "b"
	restored := newEpisodeHistory(store, "site", "alice")
	if restored.position(progressIdentity(&d), 1) != 13 || restored.position(key, 2) != 35 || restored.position(key, 0) != 0 {
		t.Fatal(restored.shows)
	}
	if newEpisodeHistory(store, "site", "bob").position(key, 2) != 0 || newEpisodeHistory(store, "other", "alice").position(key, 1) != 0 {
		t.Fatal("wrong scope")
	}
	d.Year = "2026"
	if key == progressIdentity(&d) {
		t.Fatal("wrong year")
	}
	for i := range 25 {
		h.shows[fmt.Sprint(i)] = map[int]episodeCheckpoint{1: {Seconds: 10, Updated: int64(i + 1)}}
	}
	h.prune(26)
	if len(h.shows) != 20 || h.position("0", 1) != 0 {
		t.Fatal(h.shows)
	}
	h.prune(time.Now().Add(121 * 24 * time.Hour).Unix())
	if len(h.shows) != 0 {
		t.Fatal("stale progress")
	}
}

func TestLocalDownloadPermission(t *testing.T) {
	cfg := androidHomeConfig{StorageType: "localstorage", EnableOfflineDownload: true}
	if cfg.downloads() {
		t.Fatal("missing server permission")
	}
	cfg.CanManageOfflineDownload = true
	if !cfg.downloads() || cfg.canAdmin() {
		t.Fatal("local download and admin permissions must be independent")
	}
}

func TestPhoneDisplayAndMenu(t *testing.T) {
	a := &app{store: &deviceStore{dir: t.TempDir()}, router: ui.NewRouter("/"), api: newAPIClient("https://site.example", ""), username: ui.NewSignal("用户"), mobileConfig: ui.NewSignal(androidHomeConfig{StorageType: "redis", ManageUsersRole: "admin", EnableOfflineDownload: true, CanManageOfflineDownload: true}), update: newReleaseUpdateUI(defaultSettings()), unread: ui.NewSignal(120)}
	a.update.release.Set(releaseManifest{Version: "1.2.3"})
	tt := newTestUI(t, func() {
		testPhoneTabs(a, func() { ui.Column().Style(pageStyle).Children(a.phoneDisplaySettings) })
	}, 320, 700)
	defer tt.Close()
	for _, label := range []string{"禁用背景图渲染 · 关", "禁用分集名获取 · 关", "我的"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
	}
	if p := a.store.loadSettings(); !p.DisableBackdrop || !p.DisableEpisodeTitles {
		t.Fatal(p)
	}
	if !tt.HasText("99+") || !tt.HasText("设置提醒") || !tt.HasText("离线下载") {
		t.Fatal(tt.Texts())
	}
	menu, ok := tt.Find("用户菜单")
	if !ok || menu.W != 288 || menu.Y+menu.H > 700 || tt.HasText("账号与设置") || !tt.HasText("登出") {
		t.Fatal(menu)
	}
	t.Log("menu", menu)
	capturePhone(t, tt, "menu-320")
	a.mobileConfig.Set(androidHomeConfig{StorageType: "localstorage"})
	tt.Advance(time.Second)
	if tt.HasText("通知中心") || tt.HasText("管理面板") || tt.HasText("离线下载") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("设置"); err != nil || a.router.Path() != "/settings" {
		t.Fatal(err, a.router.Path())
	}
}

func TestPhoneLiveNavigation(t *testing.T) {
	ch := []liveItem{{Group: "体育", URL: "1"}, {Group: "新闻", URL: "2"}, {Group: "体育", URL: "3"}, {Group: "体育"}, {Group: "体育", URL: "4"}}
	if p, n := adjacentChannels(ch, 2, "体育", ""); p != 0 || n != 4 {
		t.Fatal(p, n)
	}
	for _, tab := range phoneTabs(androidHomeConfig{CanWatchWebLive: true}, false) {
		if tab.label == "直播" && tab.path != "/live" {
			t.Fatal("legacy web live tab", tab)
		}
	}
}

func TestPhoneAdminChanges(t *testing.T) {
	var data, current adminSnapshot
	raw := `{"Role":"admin","TVBoxKeys":["one"],"Config":{"ThemeConfig":{"customCSS":"keep","enableCache":true},"SourceConfig":[{"key":"one","from":"custom","proxyMode":true}],"LiveConfig":[{"key":"tv","proxyMode":"full"}]}}`
	for _, out := range []*adminSnapshot{&data, &current} {
		if err := json.Unmarshal([]byte(raw), out); err != nil {
			t.Fatal(err)
		}
	}
	patch, err := adminPatch(data, current, "theme", map[string]any{"rateBadgeStyle": "medal"})
	if err != nil || string(patch.(map[string]json.RawMessage)["customCSS"]) != `"keep"` {
		t.Fatal(patch, err)
	}
	if _, err = adminPatch(data, current, "theme", map[string]any{"homeBackgroundImage": "file:///bad"}); err == nil {
		t.Fatal("invalid URL")
	}
	if len(data.entries("source")) != 1 || len(data.entries("live")) != 0 {
		t.Fatal("admin must only see subscribed sources")
	}
	current.Config.SourceConfig[0].Disabled = true
	if _, err = adminPatch(data, current, "source", nil); err == nil {
		t.Fatal("stale source")
	}
	current.Role = "user"
	if _, err = adminPatch(data, current, "category", nil); err == nil {
		t.Fatal("role changed")
	}
	category := adminSource{Type: "tv", Query: "国产"}
	if category.identity("category") != "国产:tv" || category.action("category", "disable")["query"] != "国产" {
		t.Fatal(category)
	}
}

func TestPhonePlaybackLock(t *testing.T) {
	a := &app{fullscreen: ui.NewSignal(true)}
	state := ui.NewSignal(platformVideoState{Ready: true, Playing: true, Duration: time.Minute})
	want := ui.NewSignal(true)
	seeks := 0
	tt := newTestUI(t, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.androidVideoControls(nil, androidPlayback{title: longFixture}, false, state, ui.NewSignal(""), ui.NewSignal(.25), want, ui.NewSignal(false), ui.NewSignal(0), nil, func() {}, func() { want.Set(!want.Peek()) }, func(int) {}, func() { seeks++ }, 10, func(int64) {})
		})
	}, 700, 320)
	defer tt.Close()
	if _, ok := tt.Find("保存视频截图"); !ok {
		t.Fatal("landscape capture absent")
	}
	if err := tt.Click("锁定画面"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if _, ok := tt.Find("播放进度"); ok {
		t.Fatal("locked controls still visible")
	}
	p := ui.Point{X: 240, Y: 145}
	tt.FingerDown(p)
	tt.FingerMove(ui.Point{X: 500, Y: 145})
	tt.FingerUp(ui.Point{X: 500, Y: 145})
	for range 2 {
		tt.FingerDown(p)
		tt.FingerUp(p)
		tt.Advance(80 * time.Millisecond)
	}
	if seeks != 0 || !want.Peek() {
		t.Fatal("lock leaked gesture")
	}
	if err := tt.Click("解锁画面"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Millisecond)
	if _, ok := tt.Find("暂停"); !ok {
		t.Fatal("controls not restored")
	}
}

func TestAggregateBadges(t *testing.T) {
	var group []searchResult
	for i, n := range []int{0, 5, 4, 4, 5, 4} {
		group = append(group, searchResult{SourceName: []string{"甲", "乙", "甲", "乙", "", "乙"}[i], Episodes: make([]string, n)})
	}
	if b := aggregateBadges(group[:5], "2025"); b.source != "2 个片源" || b.episodes != 5 {
		t.Fatal(b)
	}
	if b := aggregateBadges(group, "2025"); b.episodes != 4 {
		t.Fatal(b)
	}
}

func TestPhoneRemote(t *testing.T) {
	var sent []map[string]any
	tt := newTestUI(t, func() {
		ui.Column().Style(pageStyle).Children(func() {
			remoteControls([]remoteDevice{{"one", "客厅", "/tv"}, {"two", "卧室", "/tv"}}, ui.NewSignal(""), ui.NewSignal(false), func(path string, p map[string]any) {
				if path != "/api/tv-remote/key" || p["deviceId"] != "two" {
					t.Fatal(path, p)
				}
				sent = append(sent, p["command"].(map[string]any))
			})
		})
	}, 320, 700)
	defer tt.Close()
	for _, l := range []string{"卧室 · /tv", "遥控确认", "3"} {
		if err := tt.Click(l); err != nil {
			t.Fatal(err)
		}
	}
	rect, ok := tt.Find("遥控右")
	if !ok || rect.X+rect.W > 320 {
		t.Fatal(rect)
	}
	point := ui.Point{X: rect.X + 12, Y: rect.Y + 12}
	tt.Touch(1, ui.TouchBegan, point)
	tt.Advance(380 * time.Millisecond)
	if len(sent) != 3 || sent[0]["key"] != "ok" || sent[1]["digit"] != "3" || sent[2]["key"] != "right" || sent[2]["repeat"] != false {
		t.Fatal(sent)
	}
	tt.Advance(130 * time.Millisecond)
	tt.Touch(1, ui.TouchCanceled, point)
	tt.Advance(time.Second)
	if len(sent) != 4 || sent[3]["repeat"] != true {
		t.Fatal(sent)
	}
}

func TestPhoneFilterEdge(t *testing.T) {
	var region func() string
	tt := newTestUI(t, func() {
		ui.Column().Style(pageStyle, s.Padding(16)).Children(func() {
			ui.Box().Style(s.Height(560))
			q := discoverFilters("anime")
			region = func() string { return q().Get("region") }
		})
	}, 320, 700)
	defer tt.Close()
	if err := tt.Click("地区"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	panel, ok := tt.Find("地区筛选项")
	anchor, _ := tt.Find("地区")
	t.Log("region", panel, anchor)
	if !ok || panel.Y+panel.H > anchor.Y+1 || panel.Y < 16 || panel.X+panel.W > 304 {
		t.Fatal(panel, anchor)
	}
	tt.Scroll(ui.Point{X: panel.X + 50, Y: panel.Y + 100}, 0, 200)
	tt.Advance(time.Second)
	if err := tt.Click("澳大利亚"); err != nil || region() != "澳大利亚" {
		t.Fatal(err, region())
	}
}

func TestPhoneEpisodeInnerScroll(t *testing.T) {
	d := &searchResult{Episodes: make([]string, 500)}
	outer := ui.NewScrollState()
	tt := newTestUI(t, func() {
		ui.ScrollView().TrackScroll(outer).Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
				ui.Box().Style(s.Height(610))
				newEpisodeView(d, 448).render(d, 448, func(int) {}, false)
			})
		})
	}, 320, 700)
	defer tt.Close()
	tt.Advance(time.Second)
	cell, ok := tt.Find("正在播放 第 449 集")
	panel, _ := tt.Find("分集列表")
	if !ok || cell.Y < panel.Y || cell.Y+cell.H > panel.Y+panel.H+1 || outer.Y() != 0 {
		t.Fatal(panel, cell, outer.Y())
	}
}

func TestFavoriteCardProgressAndHold(t *testing.T) {
	a := &app{router: ui.NewRouter("/favorites"), mobileConfig: ui.NewSignal(androidHomeConfig{})}
	e := libraryEntry{Source: "site", ID: "42"}
	e.Title, e.TotalEpisodes, e.Year = longFixture, 112, "2025"
	old, latest := e, e
	old.Index, old.SaveTime = 12, 10
	latest.Source, latest.Index, latest.SaveTime = "other", 103, 20
	opened := false
	tt := newTestUI(t, func() {
		a.cardActions()
		ui.Column().Style(s.Width(90)).Children(func() {
			a.favoriteCard(e, ui.NewSignal(indexProgress([]libraryEntry{latest, old})), func() { opened = true }, func(close func()) { ui.Button("取消收藏").OnClick(close) })
		})
	}, 320, 700)
	defer tt.Close()
	if !tt.HasText("103/112") || !tt.HasText("25年") {
		t.Fatal(tt.Texts())
	}
	point := ui.Point{X: 45, Y: 72}
	tt.FingerDown(point)
	tt.Advance(time.Second)
	tt.FingerUp(point)
	tt.Advance(time.Second)
	if opened || !tt.HasText("取消收藏") || !tt.HasText("立即播放") {
		t.Fatal(opened, tt.Texts())
	}
}
