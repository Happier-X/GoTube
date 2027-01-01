package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestPicturePreferences(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	if err := store.saveSettings(settings{SeekSeconds: 15}); err != nil {
		t.Fatal(err)
	}
	a := &app{store: store}
	tt := newTestUI(t, func() { a.playbackOptions(true) }, 390, 2200)
	defer tt.Close()
	for _, label := range []string{"暂停手势 · 双击", "双击快进/后退 · 10 秒", "横屏左侧上下滑动 · 默认", "横屏左侧上下滑动 · 调亮度", "横屏右侧上下滑动 · 默认", "横屏中间上下滑动 · 默认", "横屏中间上下滑动 · 调亮度", "横屏中间上下滑动 · 调音量", "横屏中间上下滑动 · 下滑退出全屏"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err)
		}
	}
	got := store.loadSettings()
	want := pictureOptions{SinglePause: true, DisableDoubleSeek: true, Landscape: [3]landscapeSwipe{swipeVolume, swipeNone, swipeLight}}
	if got.Gestures != want || got.SeekSeconds != 15 {
		t.Fatal(got.Gestures, got.SeekSeconds)
	}
}

func TestPictureLandscapeSwipes(t *testing.T) {
	for _, tc := range []struct {
		full   bool
		w, h   float32
		custom bool
	}{{false, 390, 844, false}, {true, 390, 844, false}, {true, 844, 390, true}} {
		a := &app{fullscreen: ui.NewSignal(tc.full)}
		level := ""
		c := androidPlayback{gestures: pictureOptions{Landscape: [3]landscapeSwipe{swipeVolume, swipeNone, swipeStep}}, level: func(kind string, _ float64) { level = kind }}
		tt := newTestUI(t, func() {
			a.androidVideoControls(nil, c, false, ui.NewSignal(platformVideoState{Ready: true, Playing: true, Duration: time.Hour}), ui.NewSignal(""), ui.NewSignal(.5), ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(0), nil, nil, func() {}, func(int) {}, func() {}, 10, nil)
		}, tc.w, tc.h)
		tt.Advance(5 * time.Second)
		drag := func(x float32) {
			tt.Touch(1, ui.TouchBegan, ui.Point{X: x, Y: 80})
			tt.Touch(1, ui.TouchMoved, ui.Point{X: x + 20, Y: 100})
			tt.Touch(1, ui.TouchEnded, ui.Point{X: x - 90, Y: 160})
			tt.Advance(time.Millisecond)
		}
		drag(100)
		if tc.custom {
			if level != "音量" {
				t.Fatal(tc, level)
			}
			level = ""
			drag(tc.w / 2)
			if level != "" || !a.fullscreen.Peek() {
				t.Fatal("disabled strip acted")
			}
			drag(tc.w - 100)
			if a.fullscreen.Peek() {
				t.Fatal("step did not exit fullscreen")
			}
		} else if level != "亮度" {
			t.Fatal(tc, level)
		}
		tt.Close()
	}
}

func TestPictureTapSettings(t *testing.T) {
	for _, tc := range []struct {
		single, disabled, live bool
		first, second          int
		jump                   int64
	}{
		{true, true, false, 1, 2, 0},
		{true, false, false, 0, 0, -10},
		{false, true, false, 0, 1, 0},
		{true, false, true, 0, 1, 0},
	} {
		a := &app{fullscreen: ui.NewSignal(false)}
		c := androidPlayback{gestures: pictureOptions{SinglePause: tc.single, DisableDoubleSeek: tc.disabled}}
		taps := 0
		var jump int64
		tt := newTestUI(t, func() {
			a.androidVideoControls(nil, c, tc.live, ui.NewSignal(platformVideoState{Ready: true, Playing: true, Duration: time.Hour}), ui.NewSignal(""), ui.NewSignal(.5), ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(0), nil, nil, func() { taps++ }, func(int) {}, func() {}, 15, func(d int64) { jump = d })
		}, 390, 844)
		tt.Advance(5 * time.Second)
		for i, x := range []float32{100, 290} {
			for _, phase := range []ui.TouchPhase{ui.TouchBegan, ui.TouchEnded} {
				tt.Touch(1, phase, ui.Point{X: x, Y: 90})
				tt.Advance(time.Millisecond)
			}
			if i == 0 && taps != tc.first {
				t.Fatal(tc, taps)
			}
		}
		tt.Advance(time.Second)
		if taps != tc.second || jump != tc.jump {
			t.Fatal(tc, taps, jump)
		}
		tt.Close()
	}
}

func TestVerticalPictureMotion(t *testing.T) {
	p := pictureOptions{Landscape: [3]landscapeSwipe{swipeVolume, swipeNone, swipeStep}}
	for x, want := range map[float32]videoMotion{.39: motionLight, .4: motionFullscreen, .6: motionFullscreen, .61: motionVolume} {
		if p.stagePan(-115, 100, x, true, false) != want {
			t.Fatal(x)
		}
	}
	if p.stagePan(116, 100, .5, true, true) != motionSeek || p.stagePan(116, 100, .5, false, true) != motionBlocked ||
		p.stagePan(0, 100, .1, true, true) != motionVolume || p.stagePan(0, 100, .5, true, true) != motionBlocked ||
		p.stagePan(0, 100, .8, true, true) != motionFullscreen {
		t.Fatal("landscape mappings")
	}
	if swipeFullscreen(false, -52) || !swipeFullscreen(false, -53) || swipeFullscreen(false, 100) || !swipeFullscreen(true, 60) || swipeFullscreen(true, 61) || !swipeFullscreen(true, -100) {
		t.Fatal("fullscreen swipe thresholds")
	}
}

func TestPictureGestures(t *testing.T) {
	for _, scenario := range []string{"portrait", "fullscreen", "live", "member", "roomLive", "short"} {
		t.Run(scenario, func(t *testing.T) {
			full := scenario == "fullscreen"
			a := &app{fullscreen: ui.NewSignal(full)}
			state := ui.NewSignal(platformVideoState{Ready: true, Playing: true, Duration: 200 * time.Second})
			progress := ui.NewSignal(.4)
			scrubbing := ui.NewSignal(false)
			taps, seeks, skips := 0, 0, 0
			boost := false
			var levels []string
			c := androidPlayback{boost: func(on bool) { boost = on }, level: func(name string, d float64) {
				levels = append(levels, name)
				if d < 0 || d > 1 {
					t.Errorf("level %v", d)
				}
			}}
			if scenario == "roomLive" {
				c.readOnly = true
			}
			c.seekPreview = ui.NewSignal(-1.0)
			if scenario == "member" {
				c.follow = ui.NewSignal(roomVideo{})
			}
			if scenario == "short" {
				c.short = true
				c.swipe = shortSwipe(1, 3, func(i int) { skips++ })
			}
			w, h := 390, 844
			if full {
				w, h = 844, 390
			}
			tt := newTestUI(t, func() {
				a.androidVideoControls(nil, c, scenario == "live" || c.readOnly, state, ui.NewSignal(""), progress, ui.NewSignal(true), scrubbing, ui.NewSignal(0), nil, nil, func() { taps++ }, func(int) {}, func() { seeks++ }, 10, func(int64) {})
			}, float32(w), float32(h))
			defer tt.Close()
			tt.Advance(5 * time.Second)
			touch := func(phase ui.TouchPhase, x, y float32) {
				tt.Touch(1, phase, ui.Point{X: x, Y: y})
				tt.Advance(time.Millisecond)
			}
			down, move, up := ui.TouchBegan, ui.TouchMoved, ui.TouchEnded
			allowed := scenario != "member" && scenario != "live" && !c.readOnly
			touch(down, 100, 90)
			touch(move, 295, 91)
			if scrubbing.Peek() != allowed {
				t.Fatal("horizontal preview did not protect playback", scrubbing.Peek())
			}
			if seeks != 0 || progress.Peek() != .4 || (c.seekPreview.Peek() > .4) != allowed {
				t.Fatal("premature seek")
			}
			wantPreview := "02:20  (+60 秒)"
			if c.short {
				wantPreview = "02:10  (+50 秒)"
			}
			if allowed && !full && !tt.HasText(wantPreview) {
				t.Fatal(tt.Texts())
			}
			touch(up, 295, 91)
			if scrubbing.Peek() || c.seekPreview.Peek() != -1 || allowed && seeks != 1 || !allowed && seeks != 0 {
				t.Fatalf("seeks %d", seeks)
			}
			base := progress.Peek()
			touch(down, 100, 90)
			touch(move, 250, 90)
			touch(ui.TouchCanceled, 250, 90)
			if scrubbing.Peek() || c.seekPreview.Peek() != -1 {
				t.Fatal("cancelled gesture still blocking playback")
			}
			if allowed {
				touch(down, 100, 90)
				touch(move, 250, 90)
				tt.SetWindowActive(false)
				tt.Advance(time.Millisecond)
				if scrubbing.Peek() || progress.Peek() != base || seeks != 1 {
					t.Fatal("backgrounded swipe committed or left playback blocked")
				}
				tt.SetWindowActive(true)
				touch(ui.TouchCanceled, 250, 90)
			}
			touch(down, 5, 90)
			touch(up, 250, 90)
			touch(down, 100, 90)
			tt.Touch(2, down, ui.Point{X: 155, Y: 95})
			touch(up, 250, 90)
			tt.Touch(2, up, ui.Point{X: 155, Y: 95})
			if progress.Peek() != base || seeks > 1 {
				t.Fatal("cancel/edge/multitouch committed")
			}
			for _, x := range []float32{80, float32(w - 80)} {
				touch(down, x, 110)
				touch(move, x+2, 30)
				touch(up, x+2, 30)
			}
			if scenario == "short" {
				if skips != 2 || len(levels) != 0 {
					t.Fatalf("swipe %d %v", skips, levels)
				}
			} else if len(levels) < 2 || levels[0] != "亮度" || levels[len(levels)-1] != "音量" {
				t.Fatal(levels)
			}
			touch(down, 120, 90)
			tt.Advance(1100 * time.Millisecond)
			if boost != allowed {
				t.Fatal("hold", boost)
			}
			touch(up, 120, 90)
			if boost {
				t.Fatal("release rate stuck")
			}
			touch(down, 120, 90)
			tt.Advance(1100 * time.Millisecond)
			touch(ui.TouchCanceled, 120, 90)
			if boost {
				t.Fatal("rate stuck")
			}
			touch(down, 120, 90)
			tt.Advance(1100 * time.Millisecond)
			tt.SetWindowActive(false)
			tt.Advance(time.Millisecond)
			if boost {
				t.Fatal("background rate stuck")
			}
			tt.SetWindowActive(true)
			for range 2 {
				touch(down, float32(w)/2, 90)
				touch(up, float32(w)/2, 90)
			}
			if ((scenario == "member" || c.readOnly) && taps != 0) || (scenario != "member" && !c.readOnly && taps != 1) {
				t.Fatalf("toggle %d", taps)
			}
			if scenario == "portrait" || full {
				tt.Advance(5 * time.Second)
				x := float32(w) / 2
				from, to := float32(90), float32(25)
				if full {
					to = 165
				}
				touch(down, x, from)
				touch(move, x, to)
				touch(ui.TouchCanceled, x, to)
				if a.fullscreen.Peek() != full {
					t.Fatal("cancelled fullscreen gesture committed")
				}
				touch(down, x, from)
				touch(move, x, to)
				if a.fullscreen.Peek() != full {
					t.Fatal("fullscreen changed before release")
				}
				touch(up, x, to)
				if a.fullscreen.Peek() == full {
					t.Fatal("fullscreen gesture ignored")
				}
			}
		})
	}
}

func TestCinemaGestureZones(t *testing.T) {
	for _, full := range []bool{false, true} {
		w, h := float32(390), float32(844)
		if full {
			w, h = h, w
		}
		a := &app{fullscreen: ui.NewSignal(full)}
		state := ui.NewSignal(platformVideoState{Ready: true, Playing: true, Duration: 2 * time.Hour})
		progress := ui.NewSignal(.5)
		more := ui.NewSignal(false)
		boosted := false
		var jumps []int64
		taps, seeks := 0, 0
		c := androidPlayback{title: "播放手势", cinema: &cinemaActions{more: more, sources: func() {}}, boost: func(on bool) { boosted = on }}
		tt := newTestUI(t, func() {
			a.androidVideoControls(nil, c, false, state, ui.NewSignal(""), progress, ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal(0), nil, nil, func() { taps++ }, func(int) {}, func() { seeks++ }, 15, func(step int64) { jumps = append(jumps, step) })
		}, w, h)
		tt.Advance(5 * time.Second)
		frame, ok := tt.Find("视频播放")
		if !ok {
			t.Fatal("missing video frame")
		}
		touch := func(phase ui.TouchPhase, fraction float32) {
			tt.Touch(1, phase, ui.Point{X: frame.X + frame.W*fraction, Y: frame.Y + frame.H/2})
			tt.Advance(10 * time.Millisecond)
		}
		double := func(x float32) {
			for range 2 {
				touch(ui.TouchBegan, x)
				touch(ui.TouchEnded, x)
			}
		}
		double(.34)
		double(.66)
		if len(jumps) != 2 || jumps[0] != -10 || jumps[1] != 10 || taps != 0 {
			t.Fatalf("jumps %v taps %d", jumps, taps)
		}
		if _, ok := tt.Find("手势进度预览"); !ok {
			t.Fatal(tt.Texts())
		}
		if !full {
			capturePhone(t, tt, "gesture-forward")
		}
		double(.5)
		if taps != 1 {
			t.Fatal("center toggle", taps)
		}
		touch(ui.TouchBegan, .25)
		touch(ui.TouchMoved, .75)
		if seeks != 0 || progress.Peek() != .5 {
			t.Fatal("jumped during preview")
		}
		touch(ui.TouchEnded, .75)
		if seeks != 1 || progress.Peek() != .625 {
			t.Fatal("expected 900s", seeks, progress.Peek())
		}
		touch(ui.TouchBegan, .5)
		tt.Advance(310 * time.Millisecond)
		if !boosted {
			t.Fatal("hold")
		}
		more.Set(true)
		tt.Advance(time.Millisecond)
		if boosted {
			t.Fatal("drawer must cancel hold")
		}
		touch(ui.TouchEnded, .5)
		double(.8)
		if len(jumps) != 2 || taps != 1 {
			t.Fatal("drawer leaked touches")
		}
		tt.Close()
	}
}

func TestPictureSeekLimits(t *testing.T) {
	for ms, want := range map[int64]int64{-1: 0, 0: 0, 180000: 180000, 180001: 120000, 480003: 120000, 480004: 120001, 7200000: 1800000} {
		if stageScrubSpanMs(ms) != want {
			t.Fatal(ms)
		}
	}
	for x, want := range map[float32]int64{34: -1, 35: 0, 65: 0, 66: 1} {
		if pictureTapZone(x, 100) != want {
			t.Fatal(x)
		}
	}
	if pictureSeekTarget(.01, -300, 320, time.Minute) != 0 || pictureSeekTarget(.99, 300, 320, time.Minute) != 1 || pictureSeekTarget(.5, 1, 0, time.Hour) != .5 {
		t.Fatal("invalid scrub bounds")
	}
}
