package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPhoneVideoShape(t *testing.T) {
	for _, tc := range []struct{ w, h, want int }{
		{0, 720, 0}, {1080, 0, 0}, {1920, 1080, 1}, {720, 1280, -1}, {720, 720, -1},
		{1049, 1000, -1}, {1050, 1000, -1}, {1051, 1000, 1},
	} {
		if got := phoneVideoShape(tc.w, tc.h); got != tc.want {
			t.Errorf("%dx%d shape = %d, want %d", tc.w, tc.h, got, tc.want)
		}
	}
}

func TestPhoneFullscreenExitDuringPip(t *testing.T) {
	for _, full := range []bool{false, true} {
		a := &app{fullscreen: ui.NewSignal(false), pip: &phonePip{
			shown: ui.NewSignal(false), available: ui.NewSignal(true), failed: ui.NewSignal(false),
		}}
		a.setVideoFullscreen(full)
		key := a.beginPip()
		a.exitFullscreen()
		a.leavePip(key, false)
		if a.fullscreen.Peek() || a.inPip() || a.exitFullscreen != nil {
			t.Fatal("late PiP exit restored fullscreen after back", full)
		}
		a.setVideoFullscreen(true)
		a.leavePip(key, true)
		if !a.fullscreen.Peek() || a.exitFullscreen == nil {
			t.Fatal("old stop affected new fullscreen session")
		}
	}
}
