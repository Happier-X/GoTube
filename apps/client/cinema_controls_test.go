package main

import (
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"testing"
	"time"
)

func TestQualityStartFailureRespectsPause(t *testing.T) {
	c := androidPlayback{quality: &episodeQuality{play: ui.NewSignal(false)}, picking: ui.NewSignal(false)}
	if c.canRecoverStart(true) {
		t.Fatal("failed quality switch triggered automatic source change while paused")
	}
	c.quality.play.Set(true)
	if !c.canRecoverStart(true) || c.canRecoverStart(false) {
		t.Fatal("only foreground playback should recover automatically")
	}
	c.picking.Set(true)
	if c.canRecoverStart(true) {
		t.Fatal("automatic change interrupted manual selection")
	}
}

func TestQualityProgressOnUnknownEnd(t *testing.T) {
	c := androidPlayback{quality: &episodeQuality{play: ui.NewSignal(false)}}
	last := c.rememberProgress(0, videoState{Ready: true, PositionMS: 47908, DurationMS: 80000})
	last = c.rememberProgress(last, videoState{Ready: true, Ended: true, Checkpoint: true})
	if last != 47 || c.quality.position != 47908*time.Millisecond {
		t.Fatalf("end without duration reset position: %ds / %v", last, c.quality.position)
	}
	last = c.rememberProgress(last, videoState{Ready: true, Checkpoint: true, DurationMS: 80000})
	if last != 0 || c.quality.position != 0 {
		t.Fatal("explicit restart lost")
	}
}

func TestQualityResumePrecision(t *testing.T) {
	chrome := androidPlayback{recovery: &androidRecoveryHooks{}, quality: &episodeQuality{play: ui.NewSignal(false)}}
	const position = 47908 * time.Millisecond
	chrome.quality.remember(position.Milliseconds())
	for i := 0; i < 5; i++ {
		to, manual := chrome.initialSeek(int64(chrome.quality.position/time.Second), 0, 80*time.Second)
		if manual || to != position {
			t.Fatalf("switch %d resumed at %v, want %v", i, to, position)
		}
		chrome.quality.remember(to.Milliseconds())
	}
	if to, _ := chrome.initialSeek(47, 0, 30*time.Second); to != 29*time.Second {
		t.Fatalf("shorter rendition resumed at %v", to)
	}
	chrome.quality.position = 400 * time.Millisecond
	if !chrome.waitingForDuration(0, 0) {
		t.Fatal("subsecond resume lost before duration arrived")
	}
	if to, _ := chrome.initialSeek(0, 10*time.Second, time.Minute); to != 400*time.Millisecond {
		t.Fatalf("intro reapplied on quality change: %v", to)
	}
	target := 15 * time.Second
	chrome.recovery.pendingSeek = &target
	if to, manual := chrome.initialSeek(0, 0, time.Minute); !manual || to != target {
		t.Fatalf("pending seek lost: %v", to)
	}
}

func TestQualitySwitchKeepsEpisodePlayIntent(t *testing.T) {
	episode := androidPlayback{quality: &episodeQuality{play: ui.NewSignal(true)}}
	episode.playIntent().Set(false)
	if episode.playIntent().Peek() {
		t.Fatal("changing quality resumed a paused episode")
	}
	next := androidPlayback{quality: &episodeQuality{play: ui.NewSignal(true)}}
	if !next.playIntent().Peek() {
		t.Fatal("pause carried into next episode")
	}
	episode.playIntent().Set(true)
	if !episode.playIntent().Peek() {
		t.Fatal("changing quality interrupted playback")
	}
	episode.follow = ui.NewSignal(roomVideo{Playing: false})
	if episode.playIntent().Peek() {
		t.Fatal("room pause was ignored")
	}
}

func TestCinemaScreen(t *testing.T) {
	for _, sz := range [][2]int{{320, 640}, {390, 844}, {780, 390}, {1280, 800}} {
		w, h := float32(sz[0]), float32(sz[1])
		a := &app{fullscreen: ui.NewSignal(w > h)}
		more, rate := ui.NewSignal(false), ui.NewSignal(0)
		state := ui.NewSignal(platformVideoState{Ready: true, Duration: 2 * time.Hour})
		selected := ""
		chrome := androidPlayback{title: "山海之间的漫长旅程", episode: "第 2 集", nextEpisode: func() { selected = "下一集" }, cinema: &cinemaActions{more: more, episodes: func() { selected = "选集" }, sources: func() { selected = "线路" }}}
		d := searchResult{Title: chrome.title, Year: "2026", TypeName: "电视剧", Episodes: make([]string, 36), SourceName: "本地测试片源", Desc: "一段穿过群山、抵达海岸的旅程。"}
		choice := androidWatchChoices{episodes: newEpisodeView(&d, 1), selectEpisode: func(index int) { selected = fmt.Sprint(index) }}
		tt := newTestUI(t, func() {
			ui.Current().SetTheme(ui.DarkTheme().WithAccent(videoAccent))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				a.androidVideoControls(nil, chrome, false, state, ui.NewSignal(""), ui.NewSignal(.25), ui.NewSignal(false), ui.NewSignal(false), rate, nil, nil, func() {}, rate.Set, func() {}, 10, func(int64) {})
				facts := ui.NewSignalFunc(watchFacts{info: doubanInfo{Genres: []string{"剧情", "冒险"}, Countries: []string{"中国大陆"}, Actors: []doubanPerson{{Name: "苏清"}, {Name: "安予"}, {Name: "梁舟"}}, Directors: []doubanPerson{{Name: "林海"}}}}, nil)
				ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
					a.watchInfo(&d, 1, choice, func() { selected = "全部选集" }, func() { watchFavorite(ui.NewSignal(false), ui.NewSignal(false), func() {}) }, facts)
				})
			})
			cinemaDrawer(more, "播放工具", func() { ui.Text("更多工具") })
		}, w, h)
		tt.Advance(time.Second)
		capturePhone(t, tt, fmt.Sprintf("cinema-%d", sz[0]))
		frame, ok := tt.Find("视频播放")
		height := h
		if w <= h {
			height = w * 9 / 16
		}
		if !ok || frame.H < height-1 || frame.H > height+1 || frame.W != w {
			t.Fatal(frame)
		}
		if info, visible := tt.Find("影片与选集"); visible != (w <= h) || visible && (info.Y < frame.H-1 || info.H <= 0) {
			t.Fatal("inline panel", info)
		}
		if w <= h {
			first, _ := tt.Find("第 1 集")
			last, ok := tt.Find("第 6 集")
			if !ok || first.Y != last.Y {
				t.Fatal("quick episodes wrapped", first, last)
			}
			if err := tt.Click("全部选集"); err != nil || selected != "全部选集" {
				t.Fatal(err, selected)
			}
			if err := tt.Click("第 3 集"); err != nil || selected != "2" {
				t.Fatal(err, selected)
			}
		}
		full := "全屏"
		if w > h {
			full = "退出全屏"
		}
		edge := float32(0)
		for _, label := range []string{"播放", "下一集", "选集", "播放倍速", "线路", "更多", full} {
			r, ok := tt.Find(label)
			if !ok || r.X < edge-1 || r.X+r.W > w+1 || r.Y < frame.H-70 || r.Y+r.H > frame.H+1 || r.W < 39 {
				t.Errorf("%v %s %+v", sz, label, r)
			}
			edge = r.X + r.W
		}
		for _, label := range []string{"下一集", "选集", "线路"} {
			if err := tt.Click(label); err != nil || selected != label {
				t.Fatal(label, err, selected)
			}
		}
		if err := tt.Click("更多"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		panel, ok := tt.Find("播放工具")
		if !ok || panel.X+panel.W != w || panel.W != min(w, 380) || panel.H != h {
			t.Error(panel)
		}
		tt.Key(0, ui.KeyEscape)
		tt.Advance(time.Second)
		if more.Peek() {
			t.Fatal("返回未关闭面板")
		}
		for _, choice := range []struct {
			label string
			index int
		}{{"0.5×", 5}, {"2.5×", 6}, {"3×", 7}, {"1.25×", 1}} {
			if err := tt.Click("播放倍速"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if err := tt.Click(choice.label); err != nil || rate.Peek() != choice.index {
				t.Fatal(choice.label, err, rate.Peek())
			}
			tt.Advance(time.Second)
		}
		if w <= h {
			a.fullscreen.Set(true)
			tt.Advance(time.Second)
			if f, _ := tt.Find("视频播放"); f.H != h || tt.HasText("演职员") {
				t.Fatal(f)
			}
			a.exitFullscreen = func() { a.fullscreen.Set(false) }
			a.androidBack()
			tt.Advance(time.Second)
			if !tt.HasText("演职员") {
				t.Fatal("watch info not restored")
			}
		}
		tt.Close()
	}
}
