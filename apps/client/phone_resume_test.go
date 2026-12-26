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
			record := libraryEntry{playRecord: playRecord{Index: tc.episode, PlayTime: tc.seconds, TotalTime: 90}}
			if got := episodeStartFor(record, 3, tc.hidden); got != tc.want {
				t.Fatal(got, tc.want)
			}
		})
	}
}

func TestPhonePlayActionAndPrevious(t *testing.T) {
	a := &app{router: ui.NewRouter("/detail/tv/1"), fullscreen: ui.NewSignal(false)}
	d := &searchResult{Title: "山海之间", Source: "tv", ID: "1", Episodes: []string{"a", "b", "c"}}
	v := newEpisodeView(d, -1)
	v.hidden.Set(map[int]bool{1: true})
	record := ui.NewSignal(libraryEntry{playRecord: playRecord{Index: 1, PlayTime: 90, TotalTime: 90}})
	tt := ui.NewTester(func() { a.phonePlayAction(d, v, record) }, 320, 640)
	if err := tt.Click("播放第 3 集"); err != nil || a.router.Location() != "/play/tv/1/2?position=0" {
		t.Fatal(err, a.router.Location())
	}
	tt.Close()
	v = newEpisodeView(d, 2)
	v.hidden.Set(map[int]bool{1: true})
	target := -1
	tt = ui.NewTester(func() {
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
	record := ui.NewSignal(libraryEntry{playRecord: playRecord{Index: 56, PlayTime: 27.8, TotalTime: 60, TotalEpisodes: 80}})
	tt := ui.NewTester(func() {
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
