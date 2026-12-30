package main

import (
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestAndroidScrubEnd(t *testing.T) {
	a := &app{fullscreen: ui.NewSignal(false)}
	state := ui.NewSignal(platformVideoState{Ready: true, Playing: true, Duration: time.Minute})
	dragging := ui.NewSignal(false)
	progress := ui.NewSignal(.95)
	var send func(platformVideoState)
	var ends, interrupted, errors, seeks int
	tester := newTestUI(t, func() {
		var seek func(time.Duration)
		send, seek = watchAndroidScrubEnd(dragging, func(current platformVideoState) {
			if current.Error != "" {
				errors++
			} else if current.Ended {
				ends++
			}
		}, func(time.Duration) { seeks++ }, func() { interrupted++ })
		a.androidVideoControls(nil, androidPlayback{}, false, state, ui.NewSignal(""), progress,
			ui.NewSignal(true), dragging, ui.NewSignal(0), nil, nil, func() {}, func(int) {},
			func() { seek(time.Duration(progress.Peek() * float64(time.Minute))) }, 10, func(int64) {})
	}, 390, 844)
	defer tester.Close()
	slider, ok := tester.Find("播放进度")
	if !ok {
		t.Fatal("missing slider")
	}
	at := ui.Point{X: slider.X + slider.W/3, Y: slider.Y + slider.H/2}
	end := platformVideoState{Ready: true, Duration: time.Minute, Ended: true}
	tester.FingerDown(at)
	send(end)
	send(end)
	if !dragging.Peek() || ends != 0 {
		t.Fatal("completion published before release", dragging.Peek(), ends)
	}
	tester.FingerUp(at)
	if interrupted != 1 || ends != 0 || seeks != 1 {
		t.Fatal("rewind lost to auto-next", interrupted, ends)
	}
	tester.FingerDown(at)
	send(end)
	send(end)
	tester.FingerCancel()
	if ends != 1 || interrupted != 1 {
		t.Fatal("cancel must deliver exactly one completion", ends, interrupted)
	}
	tester.FingerDown(at)
	send(end)
	send(platformVideoState{Ended: true, Error: "decoder"})
	if errors != 1 {
		t.Fatal("decoder error hidden")
	}
	tester.FingerCancel()
	if ends != 1 {
		t.Fatal("stale completion after decoder error")
	}
	right := ui.Point{X: slider.X + slider.W - 1, Y: at.Y}
	tester.FingerDown(right)
	send(end)
	tester.FingerUp(right)
	if ends != 2 || interrupted != 1 || seeks != 1 {
		t.Fatal("release at end should finish once without restarting", ends, interrupted, seeks)
	}
	// A horizontal swipe on the picture must have the same precedence as
	// the slider, including when the last frame arrives during the preview.
	tester.Advance(5 * time.Second)
	tester.Touch(1, ui.TouchBegan, ui.Point{X: 300, Y: 90})
	tester.Touch(1, ui.TouchMoved, ui.Point{X: 120, Y: 90})
	send(end)
	tester.Touch(1, ui.TouchEnded, ui.Point{X: 120, Y: 90})
	if dragging.Peek() || ends != 2 || interrupted != 2 || seeks != 2 || progress.Peek() >= 1 {
		t.Fatal("horizontal rewind lost to auto-next", ends, interrupted, seeks, progress.Peek())
	}
	send(end)
	if ends != 3 {
		t.Fatal("normal completion blocked")
	}
}

func TestAndroidPlaybackControlsTouch(t *testing.T) {
	a := &app{fullscreen: ui.NewSignal(false)}
	state := ui.NewSignal(platformVideoState{Ready: true, Playing: true, Duration: 2 * time.Minute})
	problem := ui.NewSignal("")
	progress := ui.NewSignal(.2)
	wantPlay, dragging, picker := ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(false)
	rate := ui.NewSignal(0)
	seeks, retries := 0, 0
	var jump int64
	tester := newTestUI(t, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			a.androidVideoControls(nil, androidPlayback{title: "测试影片", episode: "第 2 集", picking: picker}, false,
				state, problem, progress, wantPlay, dragging, rate,
				func() { picker.Set(true) }, func() { retries++ }, func() { wantPlay.Set(!wantPlay.Peek()) }, rate.Set, func() { seeks++ }, 10, func(step int64) { jump = step })
		})
	}, 390, 780)
	defer tester.Close()
	tap := func(point ui.Point) {
		tester.FingerDown(point)
		tester.FingerUp(point)
	}
	find := func(label string) ui.Rect {
		t.Helper()
		bounds, ok := tester.Find(label)
		if !ok {
			t.Fatalf("missing %q", label)
		}
		return bounds
	}
	center := func(r ui.Rect) ui.Point { return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2} }
	absent := func(label string) {
		t.Helper()
		if _, ok := tester.Find(label); ok {
			t.Fatalf("unexpected %q", label)
		}
	}

	tester.Advance(5 * time.Second)
	absent("暂停")
	tap(ui.Point{X: 200, Y: 95})
	tap(center(find("暂停")))
	tester.Advance(5 * time.Second)
	find("播放")
	tap(center(find("播放")))

	tap(center(find("快退 10 秒")))
	if jump != -10 {
		t.Fatalf("quick seek = %d", jump)
	}
	slider := find("播放进度")
	left := ui.Point{X: slider.X + slider.W/3, Y: slider.Y + slider.H/2}
	right := ui.Point{X: slider.X + slider.W*3/4, Y: left.Y}
	tester.FingerDown(left)
	tester.FingerMove(right)
	tester.Advance(5 * time.Second)
	if !dragging.Peek() || seeks != 0 || progress.Peek() < .7 {
		t.Fatalf("drag preview: dragging=%v, seeks=%d, progress=%v", dragging.Peek(), seeks, progress.Peek())
	}
	tester.FingerUp(right)
	if dragging.Peek() || seeks != 1 {
		t.Fatalf("release: dragging=%v, seeks=%d", dragging.Peek(), seeks)
	}
	committed := progress.Peek()
	tester.FingerDown(left)
	tester.FingerCancel()
	if dragging.Peek() || seeks != 1 || progress.Peek() != committed {
		t.Fatalf("cancel: dragging=%v, seeks=%d, progress=%v", dragging.Peek(), seeks, progress.Peek())
	}

	tap(center(find("选集与换源")))
	tester.Advance(5 * time.Second)
	find("暂停")
	picker.Set(false)
	a.fullscreen.Set(true)
	tester.Resize(780, 390)
	find("退出全屏")
	state.Set(platformVideoState{Ready: true, Playing: true})
	tester.Advance(time.Millisecond)
	absent("播放进度")
	problem.Set("MediaPlayer 1/-1004")
	tester.Advance(5 * time.Second)
	tap(center(find("重试播放")))
	if !a.fullscreen.Peek() || retries != 1 {
		t.Fatalf("retry: fullscreen=%v, retries=%d", a.fullscreen.Peek(), retries)
	}
}

func TestAndroidLiveDisablesSeeking(t *testing.T) {
	video := platformVideoState{Ready: true, Duration: time.Minute}
	if canScrubVideo(true, video, "") || canScrubVideo(false, video, "媒体错误") {
		t.Fatal("live and failed playback must not seek")
	}
	video.Ready = false
	if canScrubVideo(false, video, "") {
		t.Fatal("playback must be ready before seeking")
	}
}

func TestAndroidFullscreenPickerKeepsPlaybackRoute(t *testing.T) {
	a := &app{fullscreen: ui.NewSignal(true)}
	open := ui.NewSignal(true)
	a.exitFullscreen = func() { a.fullscreen.Set(false) }
	detail := &searchResult{Title: "测试影片", SourceName: "原片源", Episodes: []string{"one", "two"}}
	sources := ui.NewSignalFunc([]searchResult{{Source: "alternate", SourceName: "备用片源"}}, nil)
	var episode int
	var source string
	session := &androidRecoverySession{previousSource: detail}
	tester := newTestUI(t, func() {
		a.fullscreenBackShortcut("android")
		a.androidWatchPicker(detail, 0, open, ui.NewSignal(false), androidWatchChoices{
			autoSwitch: session, sources: sources, status: ui.NewSignal(""), searching: ui.NewSignal(false), findSources: func() {},
			selectEpisode: func(index int) { episode = index; open.Set(false) },
			chooseSource:  func(item searchResult) { source = item.Source; open.Set(false) },
		})
	}, 780, 390)
	defer tester.Close()
	click := func(label string) {
		t.Helper()
		if err := tester.Click(label); err != nil {
			t.Fatal(err)
		}
	}
	current, ok := tester.Find("正在播放 第 1 集")
	if !ok || current.X < 780-380 {
		t.Fatalf("current episode should be marked in the right panel: %v (%v)", current, ok)
	}
	click("第 2 集")
	if episode != 1 || open.Peek() || !a.fullscreen.Peek() {
		t.Fatal("episode choice should close the panel and preserve fullscreen")
	}
	open.Set(true)
	tester.Advance(time.Millisecond)
	click("换源")
	click("停止本次自动换源")
	if !session.disabled || session.previousSource != nil || !open.Peek() {
		t.Fatal("stopping automatic switching must preserve manual selection")
	}
	click("备用片源")
	if source != "alternate" || open.Peek() || !a.fullscreen.Peek() {
		t.Fatal("source choice should close the panel and preserve fullscreen")
	}
	open.Set(true)
	tester.Advance(time.Millisecond)
	edge := ui.Point{X: 4, Y: 150}
	tester.FingerDown(edge)
	tester.Advance(200 * time.Millisecond)
	if !open.Peek() {
		t.Fatal("a pending edge gesture must not dismiss the picker on touch down")
	}
	tester.FingerCancel()
	if !open.Peek() {
		t.Fatal("a canceled edge touch must leave the picker open for system back")
	}
	tester.Key(0, ui.KeyEscape)
	if open.Peek() || !a.fullscreen.Peek() {
		t.Fatal("first back should dismiss the panel")
	}
	tester.Key(0, ui.KeyEscape)
	if a.fullscreen.Peek() {
		t.Fatal("second back should exit fullscreen")
	}
}
