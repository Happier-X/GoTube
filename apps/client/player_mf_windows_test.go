package main

import (
	"errors"
	"math"

	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

type mfTestEngine struct {
	state  ui.VideoState
	err    error
	pos    time.Duration
	seeks  []time.Duration
	rate   float64
	closes int
}

func (e *mfTestEngine) SetWake(func()) {}
func (e *mfTestEngine) Frame(time.Time) (ui.VideoPicture, bool, bool) {
	return ui.VideoPicture{}, false, e.state == ui.VideoReady
}
func (e *mfTestEngine) Interval() time.Duration       { return time.Millisecond }
func (e *mfTestEngine) State() (ui.VideoState, error) { return e.state, e.err }
func (e *mfTestEngine) Size() (int, int)              { return 0, 0 }
func (e *mfTestEngine) Duration() time.Duration       { return time.Minute }
func (e *mfTestEngine) Position() time.Duration       { return e.pos }
func (e *mfTestEngine) Play()                         {}
func (e *mfTestEngine) Pause()                        {}
func (e *mfTestEngine) Seek(d time.Duration) {
	e.seeks = append(e.seeks, d)
	e.state = ui.VideoReady
}
func (e *mfTestEngine) SetLoop(bool)      {}
func (e *mfTestEngine) SetRate(r float64) { e.rate = r }
func (e *mfTestEngine) SetVolume(float64) {}
func (e *mfTestEngine) SetMuted(bool)     {}
func (e *mfTestEngine) Close() error      { e.closes++; return nil }

func mfTestPlayer(t *testing.T, state ui.VideoState) (*mfPlayer, *mfTestEngine, *ui.Tester) {
	e := &mfTestEngine{state: state}
	v := ui.NewEngineVideoPlayer(e)
	v.Pause()
	p := &mfPlayer{player: v, opened: time.Now(), rate: 1}
	tt := ui.NewTester(func() { ui.Video(v) }, 160, 90)
	t.Cleanup(tt.Close)
	t.Cleanup(p.close)
	tt.Frame()
	return p, e, tt
}

func TestMFPlayerCommands(t *testing.T) {
	p, e, tt := mfTestPlayer(t, ui.VideoLoading)
	p.command("volume", 2)
	p.command("muted", 1)
	p.command("rate", 1.5)
	p.command("rate", math.NaN())
	p.command("rate", -1)
	if p.player.Volume() != 1 || !p.player.Muted() || p.player.Rate() != 1.5 {
		t.Fatal("audio or rate")
	}
	p.command("volume", .3)
	p.command("muted", 0)
	p.command("play", 0)
	if s, b := p.snapshot(); s.Playing || !b.waiting || p.player.Muted() || p.player.Volume() != .3 {
		t.Fatalf("loading %+v %+v", s, b)
	}
	e.rate = 1
	e.state = ui.VideoReady
	p.player.Play()
	tt.Frame()
	if s, b := p.snapshot(); !s.Ready || !s.Playing || b.waiting || e.rate != 1.5 {
		t.Fatalf("ready %+v %+v rate %v", s, b, e.rate)
	}
	e.state = ui.VideoBuffering
	tt.Frame()
	if _, b := p.snapshot(); !b.waiting {
		t.Fatal("missing buffering")
	}
	p.command("pause", 0)
	if s, b := p.snapshot(); s.Playing || b.waiting {
		t.Fatalf("paused %+v %+v", s, b)
	}
	p.close()
	p.close()
	p.command("rate", 2)
	if s, b := p.snapshot(); s != (platformVideoState{}) || b != (mediaBuffer{}) || e.closes != 1 {
		t.Fatal("close")
	}
}

func TestMFPlayerSeek(t *testing.T) {
	p, e, tt := mfTestPlayer(t, ui.VideoLoading)
	p.command("seek", 45)
	p.command("seek", 12.5)
	const target = 12500 * time.Millisecond
	if s, _ := p.snapshot(); s.Position != target || len(e.seeks) != 0 {
		t.Fatalf("pending %+v", s)
	}
	e.state = ui.VideoReady
	p.command("play", 0)
	tt.Frame()
	p.snapshot()
	if len(e.seeks) != 1 || e.seeks[0] != target {
		t.Fatalf("seeks %v", e.seeks)
	}
	for _, pos := range []time.Duration{target, 0, 45 * time.Second} {
		e.pos = pos
		if s, _ := p.snapshot(); s.Position != target || s.Ended {
			t.Fatalf("position %v: %+v", pos, s)
		}
	}
	e.state = ui.VideoEnded
	tt.Frame()
	if s, _ := p.snapshot(); s.Ended || !s.Playing || s.Position != target || len(e.seeks) != 2 {
		t.Fatalf("late EOS %+v %v", s, e.seeks)
	}
	p.command("pause", 0)
	e.pos = target + 100*time.Millisecond
	p.snapshot()
	e.pos = 0
	if s, _ := p.snapshot(); s.Position != target+100*time.Millisecond || s.Playing {
		t.Fatalf("paused seek regressed %+v", s)
	}
	p.command("seek", 100)
	if e.seeks[2] != time.Minute {
		t.Fatal(e.seeks)
	}
	e.state = ui.VideoEnded
	e.pos = time.Minute
	tt.Frame()
	p.seek.sent = time.Now().Add(-mfSeekGuard)
	if s, _ := p.snapshot(); !s.Ended || s.Playing {
		t.Fatalf("end %+v", s)
	}
	p.command("play", 0)
	if e.seeks[len(e.seeks)-1] != 0 {
		t.Fatal("replay")
	}
}

func TestMFPlayerFailure(t *testing.T) {
	for _, src := range []string{" ", "a\x00b"} {
		if p, err := openMFPlayer(src); p != nil || err == nil {
			t.Fatal("invalid source")
		}
	}
	for _, state := range []ui.VideoState{ui.VideoLoading, ui.VideoFailed, ui.VideoEnded} {
		p, e, tt := mfTestPlayer(t, ui.VideoLoading)
		p.command("play", 0)
		e.state = state
		if state == ui.VideoFailed {
			e.err = errors.New("MF failure")
		}
		tt.Frame()
		p.opened = time.Now().Add(-mfStartupTimeout)
		s, b := p.snapshot()
		if s.Error == "" || s.Playing || s.Ended || b.waiting || p.player.Playing() || (e.err != nil && s.Error != e.err.Error()) {
			t.Fatalf("failure %v %+v %+v", state, s, b)
		}
	}
}
