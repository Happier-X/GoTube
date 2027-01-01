package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Activity ownership survives replacement of the player and the playback
// route. A late native result must never restore a different session's layout.
type phonePip struct {
	available, shown, failed *ui.Signal[bool]
	previousFull, stopped    bool
	key                      int
	ctx                      context.Context
	playback, decoder        uint64
	shape                    int
}

var pipSequence int

func (a *app) bindPhonePip() {
	ctx, stop := context.WithCancel(context.Background())
	p := &phonePip{available: ui.NewSignal(false), shown: ui.NewSignal(false), failed: ui.NewSignal(false), ctx: ctx}
	a.pip = p
	offActive := mygo.App.OnDidBecomeActive(func() {
		if a.pip == p && !a.inPip() && a.fullscreen.Peek() {
			a.syncPhoneFullscreen(true)
		}
	})
	plugin := mygo.Native(moonAndroidPlugin)
	off := plugin.On("pipExit", func(raw []byte) {
		var ev struct {
			Key     int
			Stopped bool
		}
		if json.Unmarshal(raw, &ev) == nil && a.pip == p {
			a.leavePip(ev.Key, ev.Stopped)
		}
	})
	ui.OnCleanup(func() {
		offActive()
		stop()
		off()
		if a.pip == p {
			p.previousFull = false
			a.setVideoFullscreen(false)
			a.leavePip(p.key, true)
			a.pip = nil
		}
	})
	go func() {
		var ok bool
		req, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if plugin.Call(req, "pipAvailable", nil, &ok) == nil {
			a.win.Update(func() {
				if a.pip == p {
					p.available.Set(ok)
				}
			})
		}
	}()
}

func (a *app) showPipButton(c androidPlayback) bool {
	return a.pip != nil && c.follow == nil && c.publish == nil && !c.readOnly && a.pip.available.Get()
}
func (a *app) inPip() bool          { return a.pip != nil && a.pip.shown.Peek() }
func (a *app) pipVisible() bool     { return a.pip != nil && a.pip.shown.Get() }
func (a *app) playbackActive() bool { return a.inPip() || mygo.App.IsActive() }

func (a *app) beginPip() int {
	p := a.pip
	if p == nil || !p.available.Peek() || p.shown.Peek() {
		return 0
	}
	pipSequence++
	p.key = pipSequence
	p.previousFull = a.fullscreen.Peek()
	p.stopped = false
	p.failed.Set(false)
	p.shown.Set(true)
	if !p.previousFull {
		key := p.key
		a.exitFullscreen = func() {
			if a.pip == p && p.key == key && p.shown.Peek() {
				a.setVideoFullscreen(false)
			}
		}
	}
	// Layout only. Do not force landscape or restart the official player.
	a.fullscreen.Set(true)
	return p.key
}
func (a *app) leavePip(key int, stopped bool) {
	p := a.pip
	if p == nil || p.key != key || !p.shown.Peek() {
		return
	}
	p.stopped = stopped
	p.shown.Set(false)
	if !p.previousFull {
		a.exitFullscreen = nil
	}
	a.fullscreen.Set(p.previousFull)
	if p.previousFull && !stopped {
		a.syncPhoneFullscreen(true)
	}
}
func (a *app) enterPip() {
	key := a.beginPip()
	if key == 0 {
		return
	}
	p := a.pip
	go func() {
		req, cancel := context.WithTimeout(p.ctx, 4*time.Second)
		defer cancel()
		var ok bool
		if mygo.Native(moonAndroidPlugin).Call(req, "enterPip", map[string]int{"key": key}, &ok) != nil || !ok {
			a.win.Update(func() {
				if a.pip == p && p.key == key && p.shown.Peek() {
					a.leavePip(key, false)
					p.failed.Set(true)
				}
			})
		}
	}()
}
