package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestEpisodeStartFor(t *testing.T) {
	for _, tc := range []struct {
		name    string
		episode int
		seconds float64
		hidden  map[int]bool
		want    episodeStart
	}{
		{"first visible", 0, 0, map[int]bool{0: true}, episodeStart{1, 0, "立即播放"}},
		{"resume", 2, 45.8, nil, episodeStart{1, 45, "继续播放"}},
		{"completed skips hidden", 1, 90, map[int]bool{1: true}, episodeStart{2, 0, "播放第 3 集"}},
		{"hidden history", 1, 44, map[int]bool{0: true}, episodeStart{1, 0, "播放第 2 集"}},
		{"last", 3, 90, nil, episodeStart{2, 0, "重新播放"}},
		{"all hidden", 2, 44, map[int]bool{0: true, 1: true, 2: true}, episodeStart{-1, 0, "暂无可播放分集"}},
		{"bad index", 8, 20, nil, episodeStart{0, 0, "立即播放"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := libraryEntry{Index: tc.episode, PlayTime: tc.seconds, TotalTime: 90}
			if got := episodeStartFor(record, &searchResult{Episodes: make([]string, 3)}, tc.hidden); got != tc.want {
				t.Fatal(got, tc.want)
			}
		})
	}
}

func TestEpisodeNavigationSkipsExtras(t *testing.T) {
	for _, tc := range []struct {
		titles      []string
		first, next int
	}{
		{[]string{"预告片", "第1集", "第2集预告", "第2集", "花絮"}, 1, 3},
		{[]string{"Trailer", "第２話 夜晚", "EP02【预告】", "第１話 晨光", "片花"}, 3, 1},
		{[]string{"EP1", "花絮", "EP2"}, 0, 2},
	} {
		d := searchResult{Source: "tv", EpisodeTitles: tc.titles}
		for _, title := range tc.titles {
			d.Episodes = append(d.Episodes, "play-"+title)
		}
		v := newEpisodeView(&d, tc.first)
		b := episodeBuffer{current: d}
		if got := episodeStartFor(libraryEntry{}, &d, nil); got.index != tc.first {
			t.Errorf("%v starts at %d", tc.titles, got.index)
		}
		completed := libraryEntry{Index: tc.first + 1, PlayTime: 100, TotalTime: 100}
		got := episodeStartFor(completed, &d, nil)
		if got.index != tc.next || got.label != "播放"+tc.titles[tc.next] {
			t.Errorf("%v next action %+v", tc.titles, got)
		}
		if target := b.preloadTarget(tc.first, v); target != tc.next {
			t.Errorf("%v preloads %d", tc.titles, target)
		}
		if v.previous(tc.next, len(tc.titles), nil) != tc.first || v.next(tc.next, len(tc.titles), nil) != len(tc.titles) {
			t.Errorf("unexpected previous/end %v", tc.titles)
		}
		hidden := map[int]bool{tc.next: true}
		v.hidden.Set(hidden)
		if b.preloadTarget(tc.first, v) != -1 || len(hidden) != 1 || len(v.hidden.Peek()) != 1 {
			t.Error("preloaded hidden episode or changed manual picker", tc.titles)
		}
	}
}

func TestEpisodeNavigationActionLabel(t *testing.T) {
	d := searchResult{Source: "tv", Episodes: []string{"one", "preview", "two"}, EpisodeTitles: []string{"1", "预告", "2"}}
	record := libraryEntry{Index: 1, PlayTime: 90, TotalTime: 90}
	for title, want := range map[string]string{"2": "播放第 2 集", "第2集": "播放第2集", "https://cdn.example/seg?token=test": "播放下一集", "": "播放下一集"} {
		d.EpisodeTitles[2] = title
		if got := episodeStartFor(record, &d, nil); got.index != 2 || got.label != want {
			t.Errorf("unexpected action %+v for %q", got, title)
		}
	}
}

func TestEpisodeNavigationOnlyExtras(t *testing.T) {
	d := searchResult{Source: "tv", Episodes: []string{"a", "b"}, EpisodeTitles: []string{"预告", "花絮"}}
	if episodeStartFor(libraryEntry{}, &d, nil).index != 0 || newEpisodeView(&d, 0).next(0, 2, nil) != 1 {
		t.Error("preview-only source blocked")
	}
	d.EpisodeTitles[1] = "正片"
	if episodeStartFor(libraryEntry{}, &d, map[int]bool{1: true}).index != 0 {
		t.Error("ignored explicit filter")
	}
	for _, kind := range []string{"short", "live", "directplay"} {
		d.short, d.live, d.Source = kind == "short", kind == "live", kind
		if episodeStartFor(libraryEntry{}, &d, nil).index != 0 {
			t.Error(kind)
		}
	}
}

func TestPhonePlayActionSkipsPreview(t *testing.T) {
	a := &app{router: ui.NewRouter("/detail/tv/1"), fullscreen: ui.NewSignal(true)}
	d := &searchResult{Title: "剧", Year: "2026", Source: "tv", ID: "1",
		Episodes:      []string{"preview", "one", "bonus", "two"},
		EpisodeTitles: []string{"预告片", "第1集", "花絮", "第2集"}}
	v := newEpisodeView(d, -1)
	v.history, v.progressDetail = newEpisodeHistory(nil, "site", "viewer"), d
	v.history.checkpoint(d, 3, 45)
	record := ui.NewSignal(libraryEntry{Index: 2, PlayTime: 90, TotalTime: 90})
	tt := newTestUI(t, func() { a.phonePlayAction(d, v, record) }, 320, 640)
	defer tt.Close()
	if err := tt.Click("播放第2集"); err != nil || a.router.Location() != playResultPath(*d, 3, 45) {
		t.Fatal(err, a.router.Location())
	}
	if b := (episodeBuffer{current: *d}); b.preloadTarget(1, v) != -1 {
		t.Fatal("prepared from zero despite target progress")
	}
}

func TestPhonePlayActionAndPrevious(t *testing.T) {
	// The UI harness has no native activity for orientation changes.
	a := &app{router: ui.NewRouter("/detail/tv/1"), fullscreen: ui.NewSignal(true)}
	d := &searchResult{Title: "山海之间", Source: "tv", ID: "1", Episodes: []string{"a", "b", "c"}}
	v := newEpisodeView(d, -1)
	v.hidden.Set(map[int]bool{1: true})
	record := ui.NewSignal(libraryEntry{Index: 1, PlayTime: 90, TotalTime: 90})
	tt := newTestUI(t, func() { a.phonePlayAction(d, v, record) }, 320, 640)
	if err := tt.Click("播放第 3 集"); err != nil || a.router.Location() != playResultPath(*d, 2, 0) {
		t.Fatal(err, a.router.Location())
	}
	tt.Close()
	a.fullscreen.Set(false)
	v = newEpisodeView(d, 2)
	v.hidden.Set(map[int]bool{1: true})
	target := -1
	tt = newTestUI(t, func() {
		a.androidWatchPicker(d, 2, ui.NewSignal(true), ui.NewSignal(false), androidWatchChoices{episodes: v, selectEpisode: func(i int) { target = i }})
	}, 320, 640)
	defer tt.Close()
	tt.Advance(time.Second)
	if err := tt.Click("上一集"); err != nil || target != 0 {
		t.Fatal(err, target)
	}
	v.hidden.Set(map[int]bool{0: true, 1: true})
	tt.Advance(time.Second)
	if tt.HasText("上一集") {
		t.Fatal("no visible previous episode")
	}
}

func TestShortDramaResumeAndGroup(t *testing.T) {
	a := &app{router: ui.NewRouter("/detail/short-drama/test"), api: newAPIClient("https://test.example", ""), episodeHistory: newEpisodeHistory(nil, "site", "user")}
	item := searchResult{Source: shortDramaSource, ID: "dongpian:123", Title: "测试短剧", short: true, Episodes: make([]string, 80)}
	view := a.phoneEpisodes(&item, -1, false)
	a.episodeHistory.checkpoint(&item, 53, 18)
	if view.resume(53) != 18 {
		t.Fatal("missing local episode progress")
	}
	other := item
	other.ID = "hongguo:123"
	if a.phoneEpisodes(&other, -1, false).resume(53) != 0 {
		t.Fatal("progress shared across providers")
	}
	record := ui.NewSignal(libraryEntry{Index: 56, PlayTime: 27.8, TotalTime: 60, TotalEpisodes: 80})
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			progressCaption(record)
			a.phonePlayAction(&item, view, record)
			a.detailEpisodeGrid(&item, view, record)
		})
	}, 360, 800)
	defer tt.Close()
	if view.group.Peek() != 1 || view.focus != 55 {
		t.Fatal(view.group.Peek(), view.focus)
	}
	if err := tt.Click("继续播放"); err != nil || a.router.Location() != playResultPath(item, 55, 27) {
		t.Fatal(err, a.router.Location())
	}
}

func TestDescendingEpisodesAcrossSources(t *testing.T) {
	for _, tc := range []struct {
		from, to []string
	}{
		{[]string{"EP01", "EP02", "EP03"}, []string{"第03話", "第2話", "第1話"}},
		{[]string{"EP01", "EP02", "EP03"}, []string{"ＥＰ０３", "第０２集", "第１话"}},
		{[]string{"S02E01", "S02E02", "S02E03"}, []string{"S02E03", "S2E2", "S02E01"}},
		{[]string{"S02E01", "S02E02", "S02E03"}, []string{"Ｓ０２Ｅ０３", "Ｓ２Ｅ２", "ｓ０２ｅ０１"}},
		{[]string{"EP01", "EP02", "EP03"}, []string{"第３話 重逢", "第2集：出发", "EP01 - 开场"}},
		{[]string{"S02E01", "S02E02", "S02E03"}, []string{"Ｓ０２Ｅ０３ 重逢", "S02E02:出发", "s2e1　开场"}},
		{[]string{"S02E01", "S02E02", "S02E03"}, []string{"第２季 第０３話 重逢", "第02季第2集：出发", "第2季第1集.mkv"}},
		{[]string{"S02E01", "S02E02", "S02E03"}, []string{"第二季 第三集 重逢", "第二季第02集：出发", "第2季第一集.mkv"}},
	} {
		from := searchResult{Source: "a", ID: "1", Year: "2026", Title: "剧", Episodes: []string{"1", "2", "3"}, EpisodeTitles: tc.from}
		to := searchResult{Source: "b", ID: "2", Year: "2026", Title: "剧", Episodes: []string{"3", "2", "1"}, EpisodeTitles: tc.to}
		if got := sourceEpisodeIndex(from, to, 0); got != 2 {
			t.Errorf("switch %v: slot %d", tc.to, got)
		}
		if got := sourceEpisodeIndex(to, from, 2); got != 0 {
			t.Errorf("reverse switch %v: slot %d", tc.to, got)
		}
		h := newEpisodeHistory(nil, "site", "user")
		h.checkpoint(&from, 0, 45)
		if got, _ := h.latest(&to); got.Index != 3 || got.PlayTime != 45 {
			t.Errorf("resume %v: index %d at %v", tc.to, got.Index, got.PlayTime)
		}
		if got := episodeStartFor(libraryEntry{}, &to, nil); got.index != 2 {
			t.Errorf("first %v: slot %d", tc.to, got.index)
		}
		v := newEpisodeView(&to, 2)
		b := episodeBuffer{current: to}
		if b.preloadTarget(2, v) != 1 || v.next(2, 3, nil) != 1 {
			t.Errorf("preload/next %v", tc.to)
		}
	}
	from := searchResult{routeEpisode: "EP02"}
	for _, titles := range [][]string{{"第２話", "EP2"}, {"Ｓ０２Ｅ０２", "S01E02"}} {
		d := searchResult{Episodes: []string{"a", "b"}, EpisodeTitles: titles}
		if sourceEpisodeIndex(from, d, 0) >= 0 {
			t.Errorf("ambiguous episode %v", titles)
		}
	}
	for _, titles := range [][]string{
		{"S02E03", "S01E02", "S01E01"}, {"S02E03", "EP02", "EP01"},
		{"第３話", "第２話 上", "第１話"}, {"ＥＰ０３", "EP02", "第２話"},
	} {
		d := searchResult{Episodes: []string{"3", "2", "1"}, EpisodeTitles: titles}
		if navigationFor(&d).descending {
			t.Errorf("ambiguous order %v", titles)
		}
	}
}

func TestChineseSeasonEpisodeIdentity(t *testing.T) {
	for raw, want := range map[string]string{
		"第二季第十集": "2/10", "第十一季第二十集": "11/20", "第九季第九十九集": "9/99",
		"第2季第3集4": "", "第2季第3集４.mp4": "", "第2季第3集-第4集": "",
		"第二季第三集 预告": "", "第二季第三集 下.mp4": "", "第二季第三集 第四集": "",
		"第二季第三集 第四集 夜晚": "", "第二季第三集 第四集：出发": "",
		"第二季第三集 第三季第一集": "", "第2季第3集 4K": "", "第二季第一百集": "",
		"第十二三季第四集": "", "第2季第1 2集": "", "第2季第3集.mkv?token=1": "",
	} {
		if got := numberedEpisodeKey(raw); got != want {
			t.Errorf("%s: got %q, want %q", raw, got, want)
		}
	}
	if got := providerTitles([]string{"EP01"}, "第2季第3集 预告"); len(got) != 1 || !bonusEpisode(got[0]) {
		t.Errorf("lost preview flag: %q", got)
	}
	from := searchResult{Source: "a", ID: "1", Episodes: []string{"a"}, EpisodeTitles: []string{"第2季第3集"}}
	to := searchResult{Source: "b", ID: "2", Episodes: []string{"b"}}
	for _, other := range []string{"第1季第3集", "第2季第4集", "第2季第3集 上", "EP03", "高清"} {
		to.EpisodeTitles = []string{other}
		if sourceEpisodeIndex(from, to, 0) >= 0 || sourceEpisodeIndex(to, from, 0) >= 0 {
			t.Errorf("matched a different episode or part: %q", other)
		}
	}
	to.Episodes = []string{"a", "b", "c"}
	to.EpisodeTitles = []string{"第1季第3集", "第 ０２ 季　第 ０３ 话", "第2季第3集 预告"}
	if got := sourceEpisodeIndex(from, to, 0); got != 1 || !bonusEpisode(to.EpisodeTitles[2]) {
		t.Errorf("wrong source slot %d or preview not recognized", got)
	}
	cloud := libraryEntry{playRecord: playRecord{Index: 1, EpisodeLabel: "S02E03", PlayTime: 45, SaveTime: time.Now().UnixMilli()}}
	h := newEpisodeHistory(nil, "site", "user")
	if got := h.reconcile(&to, cloud); got.Index != 2 || got.PlayTime != 45 {
		t.Errorf("cloud slot %d at %v", got.Index, got.PlayTime)
	}
	if g := groupEpisodes(&to); len(g) != 2 || g[0].label != "S01" || g[1].label != "S02" {
		t.Errorf("groups: %v", g)
	}
	if ref := danmakuEpisode(to.EpisodeTitles[1], 1); ref.season != 2 || ref.number != 3 {
		t.Errorf("danmaku: %v", ref)
	}
	to.EpisodeTitles[2] = "S02E03"
	if sourceEpisodeIndex(from, to, 0) >= 0 || h.reconcile(&to, cloud).Index != 0 {
		t.Error("duplicate across notations must be ambiguous")
	}
}

func TestEpisodeFileSeasonNames(t *testing.T) {
	for _, name := range []string{
		"心诉.2026.S02E03.1080p.WEB-DL.H265.mkv", "心诉 S2E3 2160P.mp4",
		"心诉_Ｓ０２Ｅ０３_720p.ts", "Show.Name.S02E03.mkv", "S02E03.1080p.x264.mp4",
	} {
		if got := numberedEpisodeKey(name); got != "2/3" {
			t.Errorf("%q: key %q", name, got)
		}
	}
	for _, name := range []string{
		"心诉.2026.1080p.mkv", "心诉.2026.03.mp4", "心诉.S02E03-E04.mkv",
		"预告.心诉.S02E03.mp4", "心诉.S02E03.Part1.mkv", "心诉.S02E03.5.mp4",
		"心诉.S02E03.S02E04.mp4", "心诉.S01E03 - S02E03.mkv", "EP04 S02E03.mkv",
		"心诉.S02E03.mkv.srt", "心诉.S02E03.mp4?sig=x", "https://cdn.example/心诉.S02E03.mp4",
		"心诉.S02E03.1080p.花絮.mp4", "心诉.S02E03.mkv.mp4", "SHOWXS02E03.mkv",
	} {
		if got := numberedEpisode(name); got != "" {
			t.Errorf("unsafe file %q: %q", name, got)
		}
	}
	from, to := recoveryItem("a"), recoveryItem("b")
	from.Episodes, to.Episodes = []string{"one"}, []string{"two"}
	from.EpisodeTitles = []string{"剧.S01E02.mkv"}
	to.EpisodeTitles = []string{"剧.S02E02.mkv"}
	if sourceEpisodeIndex(from, to, 0) >= 0 {
		t.Error("different seasons treated as different movie qualities")
	}
	from.EpisodeTitles, to.EpisodeTitles = []string{"剧.S01E02.Part1.mkv"}, []string{"剧.S01E02.Part2.mkv"}
	if sourceEpisodeIndex(from, to, 0) >= 0 {
		t.Error("different parts treated as different movie qualities")
	}
}

func TestEpisodeFileFractionIsNotSeason(t *testing.T) {
	from, to := recoveryItem("a"), recoveryItem("b")
	from.Episodes, to.Episodes = []string{"full"}, []string{"split"}
	for _, label := range []string{"S02E03", "剧.S02E03.1080p.mkv"} {
		from.EpisodeTitles = []string{label}
		for _, part := range []string{"2/3", "2 / 3"} {
			to.EpisodeTitles = []string{part}
			if sourceEpisodeIndex(from, to, 0) >= 0 || sourceEpisodeIndex(to, from, 0) >= 0 {
				t.Errorf("season %q matched part %q", label, part)
			}
			if keys := uniqueSpiderLabels([]string{label, part}); len(keys) != 2 {
				t.Errorf("TVBox grouped season and part: %v", keys)
			}
		}
	}
}

func TestEpisodeFileIdentity(t *testing.T) {
	for raw, want := range map[string]string{
		"EP02.mkv": "2", "第０２集.Mp4": "2", "02.ts": "2", "ＥＰ０２.webm": "2",
		"S02E03.m4v": "2/3", "第2話.avi": "2", "EP02 归来.mp4": "2",
		"EP02.mkv.srt": "", "EP02.mp4?sig=x": "", "https://cdn.example/EP02.mp4": "",
		"1080.mp4": "", "2026.mkv": "", "EP02.5.mp4": "", "EP02-03.mp4": "",
		"02 03.mp4": "", "2　3": "", "第 2 3 集": "", "第 23 集": "23",
		"EP02 ~ EP03.mkv": "", "第2集 至 第3集": "", "EP02 + EP03": "", "EP02 / 03": "",
		"EP02 上.mp4": "", "EP02 Part.1.mkv": "", "第2集 下 夜晚": "",
		"EP02 ～　EP03.mp4": "", "第２集 至　第三集.mkv": "", "EP02 合集版.mp4": "",
		"EP02 【上集】": "", "EP02 （中篇）.ts": "", "S01E02 (下半)": "", "EP02 (1/2)": "",
		"EP02 第三人.mkv": "2", "第2集 下一个路口": "2",
		"第2集 上海之夜": "2", "EP02 下雨了": "2",
	} {
		if got := numberedEpisodeKey(raw); got != want {
			t.Errorf("%q: key %q, want %q", raw, got, want)
		}
	}
}

func TestEpisodeFileRecovery(t *testing.T) {
	from, to := recoveryItem("a"), recoveryItem("b")
	from.Episodes, to.Episodes = []string{"one"}, []string{"two"}
	from.EpisodeTitles = []string{"EP01.mkv"}
	to.EpisodeTitles = []string{"EP02.mkv"}
	if sourceEpisodeIndex(from, to, 0) >= 0 {
		t.Error("single file from a different episode treated as an alternate quality")
	}
	for _, pair := range [][2]string{
		{"EP02 上.mp4", "EP02 下.mp4"}, {"EP02 ~ EP03.mkv", "HD"},
		{"S01E02.Part1.mkv", "S01E02.Part2.mkv"}, {"第２集（上）", ""},
		{"02-03.mp4", "正片"}, {"上集.mp4", "下集.mp4"},
		{"02 上.mp4", "02 下.mp4"}, {"02 至 03.mkv", "高清"},
		{"2 3", "23"}, {"02 03.mp4", "高清"},
	} {
		from.EpisodeTitles[0], to.EpisodeTitles[0] = pair[0], pair[1]
		if sourceEpisodeIndex(from, to, 0) >= 0 || sourceEpisodeIndex(to, from, 0) >= 0 {
			t.Errorf("ambiguous file treated as alternate movie quality: %q", pair)
		}
		to.EpisodeTitles[0] = pair[0]
		if sourceEpisodeIndex(from, to, 0) != 0 {
			t.Errorf("identical file rejected: %q", pair[0])
		}
	}
	from.Episodes, to.Episodes = []string{"one", "two"}, []string{"two", "one"}
	from.EpisodeTitles, to.EpisodeTitles = []string{"EP01", "EP02"}, []string{"第２集.mkv", "第１集.mkv"}
	if sourceEpisodeIndex(from, to, 1) != 0 || !navigationFor(&to).descending {
		t.Error("reversed video files lost episode identity")
	}
	for _, label := range []string{"EP02 ~ EP03.mkv", "EP02 上.mp4", "EP02 Part.1.mkv"} {
		to.EpisodeTitles[0] = label
		if sourceEpisodeIndex(from, to, 1) >= 0 {
			t.Errorf("matched full episode to %q", label)
		}
	}
}

func TestEpisodeFileHistory(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	h := newEpisodeHistory(store, "site", "viewer")
	d := recoveryItem("a")
	d.Episodes = []string{"two", "one"}
	d.EpisodeTitles = []string{"Ｓ０２Ｅ０２.mkv", "S02E01.mp4"}
	if err := h.checkpoint(&d, 0, 76)(); err != nil {
		t.Fatal(err)
	}
	h = newEpisodeHistory(store, "site", "viewer")
	d.Episodes = []string{"different season", "one", "two"}
	d.EpisodeTitles = []string{"S01E02", "S02E01", "S02E02"}
	if got, ep := h.latest(&d); got.Index != 3 || got.PlayTime != 76 || ep.Number != "S02E02" {
		t.Fatalf("file resume: slot=%d seconds=%v label=%q", got.Index, got.PlayTime, ep.Number)
	}
	for _, title := range []string{"S02E02.mkv", "S02E02 上.mp4", "S02E02 ~ S02E03.mp4"} {
		d.EpisodeTitles[1] = title
		got, _ := h.latest(&d)
		if title == "S02E02.mkv" && got.Index != 0 || title != "S02E02.mkv" && got.Index != 3 {
			t.Errorf("%s: unexpected resume slot %d", title, got.Index)
		}
	}
}

func TestReorderedTitledHistory(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	h := newEpisodeHistory(store, "site", "viewer")
	d := searchResult{Source: "a", ID: "1", Year: "2026", Title: "剧", Episodes: []string{"two", "one"}, EpisodeTitles: []string{"第02集 夜晚", "第01集 晨光"}}
	if err := h.checkpoint(&d, 0, 76)(); err != nil {
		t.Fatal(err)
	}
	h = newEpisodeHistory(store, "site", "viewer")
	d.Episodes = []string{"three", "two", "one"}
	d.EpisodeTitles = []string{"EP03", "EP02", "EP01"}
	got, ep := h.latest(&d)
	if got.Index != 2 || got.PlayTime != 76 || ep.Number != "第02集" {
		t.Errorf("reopened index=%d time=%v number=%q", got.Index, got.PlayTime, ep.Number)
	}
	cloud := libraryEntry{playRecord: playRecord{Index: 1, EpisodeLabel: "第02集 夜晚", PlayTime: 85, SaveTime: time.Now().UnixMilli() + 100}}
	if got := h.reconcile(&d, cloud); got.Index != 2 || got.PlayTime != 85 {
		t.Errorf("cloud index=%d time=%v", got.Index, got.PlayTime)
	}
	if h.diskTail != nil {
		<-h.diskTail
	}
	reopened := newEpisodeHistory(store, "site", "viewer")
	if got, _ := reopened.latest(&d); got.Index != 2 || got.PlayTime != 85 {
		t.Errorf("persisted cloud index=%d time=%v", got.Index, got.PlayTime)
	}
	for _, label := range []string{"EP02 预告", "第02集 上", "EP02 Part 1", "第02集 花絮", "EP02 片段", "EP02.5 特别篇", "EP02 - EP03", "第2集（下）", "EP02 https://example.org/clip", "EP02 03"} {
		if n := numberedEpisode(label); n != "" {
			t.Errorf("ambiguous label %q accepted as %q", label, n)
		}
		cloud.EpisodeLabel = label
		if got := (*episodeHistory)(nil).reconcile(&d, cloud); got.Index != 0 {
			t.Errorf("ambiguous cloud label %q reused slot %d", label, got.Index)
		}
	}
	d.EpisodeTitles[0] = "EP02 预告"
	cloud.EpisodeLabel = d.EpisodeTitles[0]
	if got := (*episodeHistory)(nil).reconcile(&d, cloud); got.Index != 1 || got.PlayTime != 85 {
		t.Error("lost exact preview resume")
	}
}

func TestReorderedLegacyTitledHistory(t *testing.T) {
	d := searchResult{Source: "a", ID: "1", Year: "2026", Title: "剧", Episodes: []string{"three", "two", "one"}, EpisodeTitles: []string{"第03集 重逢", "第02集 夜晚", "第01集 晨光"}}
	h := newEpisodeHistory(nil, "site", "viewer")
	stamp := time.Now().UnixMilli()
	// Before marker extraction, only a fingerprint of the full provider
	// label was stored. The newly released third episode now occupies slot 0.
	key := progressIdentity(&d)
	h.shows[key] = map[int]episodeCheckpoint{0: {
		Owner: phoneKey("a+1"), Series: progressSeries(&d), Label: phoneKey("episode", "第02集夜晚"),
		Updated: stamp / 1000, SavedMS: stamp, Seconds: 76, Revision: 1,
	}}
	cloud := libraryEntry{playRecord: playRecord{Index: 1, PlayTime: 76, SaveTime: stamp}}
	if got := h.reconcile(&d, cloud); got.Index != 2 || got.EpisodeLabel != "第02集" || got.PlayTime != 76 {
		t.Errorf("legacy index=%d number=%q seconds=%v", got.Index, got.EpisodeLabel, got.PlayTime)
	}
	if pos := h.episodePositions(&d); pos[0].seconds != 0 || pos[1].seconds != 76 {
		t.Errorf("legacy positions: %v", pos)
	}
	for _, titles := range [][]string{{"第03集 重逢", "第02集 夜晚", "EP02 另一个标题"}, {"第03集 重逢", "第01集 晨光", "第02集 改名"}} {
		d.EpisodeTitles = titles
		if got := h.reconcile(&d, cloud); got.Index != 0 {
			t.Errorf("guessed old label for %v: %d", titles, got.Index)
		}
	}
}

func TestDescendingEpisodes(t *testing.T) {
	d := searchResult{Source: "tv", Episodes: []string{"three", "two", "one"}, EpisodeTitles: []string{"第03集", "第02集", "第01集"}}
	v := newEpisodeView(&d, 2)
	if got := episodeStartFor(libraryEntry{}, &d, nil); got.index != 2 {
		t.Fatal(got)
	}
	if v.next(2, 3, nil) != 1 || v.previous(0, 3, nil) != 1 || v.next(0, 3, nil) != 3 || v.previous(2, 3, nil) != -1 {
		t.Fatal("wrong playback order")
	}
	b := episodeBuffer{current: d}
	if b.preloadTarget(2, v) != 1 {
		t.Fatal("incorrect preload")
	}
	hidden := map[int]bool{1: true}
	v.hidden.Set(hidden)
	if b.preloadTarget(2, v) != 0 || v.previous(0, 3, hidden) != 2 {
		t.Fatal("ignored hidden episode")
	}
	finished := libraryEntry{Index: 3, PlayTime: 90, TotalTime: 90}
	if got := episodeStartFor(finished, &d, hidden); got.index != 0 || got.label != "播放第03集" {
		t.Fatal(got)
	}
	for _, titles := range [][]string{{"3", "预告", "1"}, {"3", "2"}, {"3", "3", "1"}, {"1", "2", "3"}, {"5", "2", "1"}} {
		d.EpisodeTitles = titles
		if navigationFor(&d).descending {
			t.Fatal("ambiguous order", titles)
		}
	}
}
