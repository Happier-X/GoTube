package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestWindowsVolumeControls(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	mount := func() (*platformPlayer, *ui.Tester) {
		p := new(platformPlayer)
		tt := newTestUI(t, func() {
			controls := p.bindVolume(store)
			ui.Row().Children(controls)
		}, 420, 120)
		return p, tt
	}
	check := func(p *platformPlayer, want float64) {
		t.Helper()
		if len(p.pending) != 1 || p.pending[0].Name != "volume" || p.pending[0].Value != want {
			t.Fatalf("want volume %v, got %+v", want, p.pending)
		}
	}
	p, tt := mount()
	check(p, 1)
	slider, ok := tt.Find("播放器音量")
	if !ok {
		t.Fatal(tt.Texts())
	}
	tap := func(x float32) {
		at := ui.Point{X: x, Y: slider.Y + slider.H/2}
		tt.FingerDown(at)
		tt.FingerUp(at)
	}
	tap(slider.X + slider.W/2)
	check(p, 0.5)
	tap(slider.X + 1)
	check(p, 0)
	if err := tt.Click("恢复音量"); err != nil {
		t.Fatal(err)
	}
	check(p, 0.5)
	if err := tt.Click("静音"); err != nil {
		t.Fatal(err)
	}
	check(p, 0)
	if err := store.saveSettings(settings{Theme: "dark"}); err != nil {
		t.Fatal(err)
	}
	tt.Close()
	if saved := store.loadSettings(); saved.WindowsVolume != 50 || !saved.WindowsMuted || saved.Theme != "dark" {
		t.Fatal("mute or concurrent settings change lost")
	}
	p, tt = mount()
	check(p, 0)
	if err := tt.Click("恢复音量"); err != nil {
		t.Fatal(err)
	}
	check(p, 0.5)
	tt.Close()
	p, tt = mount()
	defer tt.Close()
	check(p, 0.5)
	if err := tt.Click("静音"); err != nil {
		t.Fatal(err)
	}
	tap(slider.X + slider.W - 1)
	check(p, 1)
	if !tt.HasText("100%") {
		t.Fatal(tt.Texts())
	}
}

func TestWindowsVolumeReload(t *testing.T) {
	p := new(platformPlayer)
	p.command("volume", 0.75)
	p.Play()
	ack := p.nextID
	p.command("volume", 0)
	p.Pause()
	p.acknowledge(ack)
	if len(p.pending) != 2 || p.pending[1].Name != "pause" {
		t.Fatal(p.pending)
	}
	p.acknowledge(p.nextID)
	if len(p.pending) != 1 || p.pending[0].Name != "volume" || p.pending[0].Value != 0 {
		t.Fatal(p.pending)
	}
}
