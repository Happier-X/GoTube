package main

import (
	"fmt"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"testing"
	"time"
)

func TestCinemaScreen(t *testing.T) {
	for _, sz := range [][2]int{{320, 640}, {390, 844}, {780, 390}} {
		w, h := float32(sz[0]), float32(sz[1])
		a := &app{fullscreen: ui.NewSignal(w > h)}
		more, rate := ui.NewSignal(false), ui.NewSignal(0)
		state := ui.NewSignal(platformVideoState{Ready: true, Duration: 2 * time.Hour})
		selected := ""
		chrome := androidPlayback{title: "山海之间的漫长旅程", episode: "第 2 集", nextEpisode: func() { selected = "下一集" }, cinema: &cinemaActions{more: more, episodes: func() { selected = "选集" }, sources: func() { selected = "线路" }}}
		tt := ui.NewTester(func() {
			ui.Current().SetTheme(ui.DarkTheme().WithAccent(videoAccent))
			ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
				a.androidVideoControls(nil, chrome, false, state, ui.NewSignal(""), ui.NewSignal(.25), ui.NewSignal(false), ui.NewSignal(false), rate, nil, nil, func() {}, rate.Set, func() {}, 10, func(int64) {})
			})
			cinemaDrawer(more, "播放工具", func() { ui.Text("更多工具") })
		}, w, h)
		tt.Advance(time.Second)
		capturePhone(t, tt, fmt.Sprintf("cinema-%d", sz[0]))
		frame, ok := tt.Find("沉浸播放")
		if !ok || frame.H != h || frame.W != w {
			t.Fatal(frame)
		}
		full := "全屏"
		if w > h {
			full = "退出全屏"
		}
		edge := float32(0)
		for _, label := range []string{"播放", "下一集", "选集", "播放倍速", "线路", "更多", full} {
			r, ok := tt.Find(label)
			if !ok || r.X < edge-1 || r.X+r.W > w+1 || r.Y < h-70 || r.Y+r.H > h+1 || r.W < 39 {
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
		if err := tt.Click("播放倍速"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		if err := tt.Click("1.25×"); err != nil || rate.Peek() != 1 {
			t.Fatal(err, rate.Peek())
		}
		tt.Close()
	}
}
