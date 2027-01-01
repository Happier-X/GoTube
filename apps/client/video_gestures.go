package main

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type videoMotion int

const (
	motionTap videoMotion = iota
	motionSeek
	motionLight
	motionVolume
	motionFast
	motionSkip
	motionFullscreen
	motionBlocked
)

// Keep a single native call in flight. Each move is absolute relative to
// the start of its drag, so superseded intermediate moves can be dropped.
type levelChange struct {
	Owner, Drag uint64
	Kind        string
	Delta       float64
}

var levelOwner uint64 // UI thread

func videoLevels(feedback *ui.Signal[string]) (func(string, float64), func(), func()) {
	view := ui.Current()
	levelOwner++
	owner := levelOwner
	var drag, revision uint64
	var running, changed bool
	var pending *levelChange
	var flush func()
	flush = func() {
		if running || pending == nil {
			return
		}
		req, rev := *pending, revision
		pending = nil
		running = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			var value int
			err := mygo.Native(moonAndroidPlugin).Call(ctx, "videoLevel", req, &value)
			view.Post(func() {
				running = false
				if rev == revision && req.Kind != "" {
					if err != nil {
						feedback.Set(req.Kind + "不可用")
					} else {
						feedback.Set(fmt.Sprintf("%s  %d%%", req.Kind, value))
					}
				}
				flush()
			})
		}()
	}
	set := func(kind string, delta float64) {
		changed = true
		pending = &levelChange{owner, drag, kind, delta}
		flush()
	}
	end := func() { revision++; drag++ }
	restore := func() {
		end()
		if changed {
			set("", 0)
			changed = false
		}
	}
	return set, end, restore
}

func pictureBoostRate(short bool) float64 {
	if short {
		return 3
	}
	return 2
}

func stageScrubSpanMs(ms int64) int64 {
	if ms <= 180000 {
		return max(0, ms)
	}
	return min(ms, max(120000, ms/4))
}

func pictureSeekTarget(start, dx, width float64, duration time.Duration) float64 {
	ms := duration.Milliseconds()
	if width <= 0 || ms <= 0 {
		return start
	}
	delta := int64(float32(dx) / float32(width) * float32(stageScrubSpanMs(ms)))
	return float64(min(ms, max(0, int64(math.Round(start*float64(ms)))+delta))) / float64(ms)
}

func pictureTapZone(x, width float32) int64 {
	if x/width < .35 {
		return -1
	}
	if x/width > .65 {
		return 1
	}
	return 0
}

// Lock the direction and strip on the first movement past touch slop.
func (p pictureOptions) stagePan(dx, dy, fraction float32, seekable, landscape bool) videoMotion {
	if float32(math.Abs(float64(dx))) > float32(math.Abs(float64(dy)))*1.15 {
		if seekable {
			return motionSeek
		}
		return motionBlocked
	}
	if !landscape {
		p = pictureOptions{}
	}
	strip := 1
	if fraction < .4 {
		strip = 0
	} else if fraction > .6 {
		strip = 2
	}
	switch p.resolved(strip) {
	case swipeLight:
		return motionLight
	case swipeVolume:
		return motionVolume
	case swipeStep:
		return motionFullscreen
	}
	return motionBlocked
}

func swipeFullscreen(full bool, dy float64) bool {
	if full {
		return dy <= 60
	}
	return dy < -52
}

// Only the uncovered picture receives these touches. Transport buttons
// and the slider are higher siblings with their own pointer handlers.
func (a *app) pictureGestures(frame, surface ui.Element, chrome androidPlayback, live bool,
	state *ui.Signal[platformVideoState], problem *ui.Signal[string], progress *ui.Signal[float64],
	scrubbing *ui.Signal[bool], playing, controlsBusy func() bool, toggleControls, togglePlay, seek func(), jump func(int64)) {
	view := ui.Current()
	feedback := ui.NewSignal("")
	preview := ui.NewSignal(-1.0)
	setLevel, endLevel, restore := videoLevels(feedback)
	if chrome.level != nil {
		setLevel = chrome.level
	}
	var hold, tap, hide, releaseClick func()
	stop := func(timer *func()) {
		if *timer != nil {
			(*timer)()
			*timer = nil
		}
	}
	var last ui.Point
	var paired bool
	var tapStep int64
	var start, target float64
	mode := motionBlocked
	var suppressClick bool
	fingers := map[uint64]bool{}
	var id uint64
	var bounds ui.Rect
	endSeekPreview := func() {
		scrubbing.Set(false)
		if chrome.seekPreview != nil {
			chrome.seekPreview.Set(-1)
		}
	}
	resetMotion := func() {
		stop(&hold)
		if mode == motionFast {
			chrome.boost(false)
		}
		if mode == motionSeek {
			endSeekPreview()
		}
		mode = motionBlocked
		endLevel()
		preview.Set(-1)
		feedback.Set("")
	}
	cancel := func() {
		resetMotion()
		stop(&tap)
		stop(&hide)
		if chrome.swipe != nil {
			chrome.swipe(ui.Touch{Phase: ui.TouchCanceled, ID: id})
		}
	}
	active := view.WindowActive()
	changing := func() bool {
		// A slider drag blocks picture gestures. A picture drag shares
		// the playback guard but must not cancel itself.
		return controlsBusy() || (scrubbing.Get() && mode != motionSeek)
	}
	blocked := func() bool {
		return !active.Get() || problem.Get() != "" || changing() || (chrome.picking != nil && chrome.picking.Get())
	}
	canSeek := func() bool {
		return !chrome.readOnly && chrome.follow == nil && canScrubVideo(live, state.Peek(), problem.Peek())
	}
	canToggle := func() bool {
		return !chrome.readOnly && chrome.follow == nil && state.Peek().Ready
	}
	pauseOnSingle := func() bool {
		return !live && !chrome.short && chrome.gestures.SinglePause && canToggle()
	}
	onDouble := func() {
		if !canToggle() {
			toggleControls()
		} else if tapStep != 0 && canSeek() {
			current := state.Peek()
			to := androidSeekBy(progress.Peek(), current.Duration, tapStep)
			preview.Set(float64(to) / float64(current.Duration))
			direction := "快进"
			if tapStep < 0 {
				direction = "快退"
			}
			feedback.Set(fmt.Sprintf("%s 10 秒  ·  %s", direction, clock(to.Milliseconds())))
			jump(tapStep)
		} else if !pauseOnSingle() {
			togglePlay()
		}
	}
	hideFeedback := func() {
		hide = view.After(650*time.Millisecond, func() { feedback.Set(""); preview.Set(-1); endLevel() })
	}
	ui.Watch(func() bool { return a.fullscreen.Get() }, func(_, _ bool) { cancel() })
	ui.Watch(func() [4]bool { return [4]bool{active.Get(), problem.Get() != "", playing(), changing()} }, func(_, _ [4]bool) {
		if blocked() || (!playing() && mode == motionFast) {
			cancel()
		}
		if !active.Get() {
			restore()
			clear(fingers)
		}
	})
	if chrome.onBackground != nil {
		chrome.onBackground(func() { cancel(); restore(); clear(fingers) })
	}
	ui.OnCleanup(func() { cancel(); restore(); stop(&releaseClick) })
	// Touches starting on a transport button or slider go to the frame,
	// never to the picture sibling. A second finger there cancels a drag.
	frame.OnTouch(func(t ui.Touch) {
		if t.Phase == ui.TouchBegan {
			fingers[t.ID] = true
			cancel()
		} else if t.Phase >= ui.TouchEnded {
			delete(fingers, t.ID)
		}
	})
	surface.OnClick(func() {
		if !suppressClick && !blocked() {
			toggleControls()
		}
	})
	surface.OnTouch(func(t ui.Touch) {
		// Android emits both raw finger and synthetic pointer events.
		suppressClick = true
		stop(&releaseClick)
		if t.Phase == ui.TouchBegan {
			fingers[t.ID] = true
			bounds = surface.Bounds()
			if len(fingers) > 1 || blocked() || bounds.W <= 48 || bounds.H <= 0 || t.X < 24 || t.X > bounds.W-24 {
				cancel()
				return
			}
			id = t.ID
			paired = tap != nil
			if chrome.short {
				start = progress.Peek()
				zone := func(x float32) int {
					if x < bounds.W*.3 {
						return -1
					}
					if x > bounds.W*.7 {
						return 1
					}
					return 0
				}
				paired = paired && math.Hypot(float64(t.X-last.X), float64(t.Y-last.Y)) < 40 && zone(last.X) == zone(t.X)
			}
			stop(&tap)
			preview.Set(-1)
			mode = motionTap
			stop(&hide)
			endLevel()
			feedback.Set("")
			if paired && !chrome.short {
				mode = motionBlocked
				hideFeedback()
				onDouble()
				return
			}
			if chrome.swipe != nil {
				chrome.swipe(t)
			}
			if !chrome.short || canSeek() && playing() && chrome.boost != nil {
				delay := 300 * time.Millisecond
				if chrome.short {
					delay = 500 * time.Millisecond
				}
				hold = view.After(delay, func() {
					if mode != motionTap || blocked() {
						return
					}
					if canSeek() && playing() && chrome.boost != nil {
						mode = motionFast
						chrome.boost(true)
						feedback.Set(fmt.Sprintf("快进  %g×", pictureBoostRate(chrome.short)))
					} else if !chrome.short {
						// A held live picture consumes the press without a tap on release.
						mode = motionBlocked
					}
				})
			}
			return
		}
		if t.Phase >= ui.TouchEnded {
			delete(fingers, t.ID)
			if len(fingers) == 0 {
				releaseClick = view.After(80*time.Millisecond, func() { suppressClick = false })
			}
		}
		if t.ID != id || mode == motionBlocked {
			return
		}
		if t.Phase == ui.TouchCanceled || blocked() {
			cancel()
			return
		}
		dx, dy := float64(t.X-t.StartX), float64(t.Y-t.StartY)
		x, y := math.Abs(dx), math.Abs(dy)
		if mode == motionFast && chrome.short && max(x, y) >= 12 {
			cancel()
			return
		}
		if mode == motionTap && max(x, y) >= 12 {
			stop(&hold)
			stop(&tap)
			switch {
			case !chrome.short:
				mode = chrome.gestures.stagePan(float32(x), float32(y), t.StartX/bounds.W, canSeek(), a.fullscreen.Peek() && bounds.W > bounds.H)
			case x > 1.25*y && canSeek():
				mode = motionSeek
			case y > 1.25*x && chrome.swipe != nil:
				mode = motionSkip
			case y > 1.25*x && t.StartX < bounds.W/2:
				mode = motionLight
			case y > 1.25*x:
				mode = motionVolume
			default:
				cancel()
				return
			}
			if mode == motionSeek {
				if !chrome.short {
					start = progress.Peek()
				}
				scrubbing.Set(true)
			}
		}
		switch mode {
		case motionSeek:
			if !canSeek() {
				cancel()
				return
			}
			if chrome.short {
				span := min(.5, float64(3*time.Minute)/float64(state.Peek().Duration))
				target = min(1, max(0, start+dx/float64(bounds.W)*span))
			} else {
				target = pictureSeekTarget(start, dx, float64(bounds.W), state.Peek().Duration)
			}
			preview.Set(target)
			if chrome.seekPreview != nil {
				chrome.seekPreview.Set(target)
			}
			duration := float64(state.Peek().Duration)
			feedback.Set(fmt.Sprintf("%s  (%+.0f 秒)", clock(int64(target*duration/1e6)), (target-start)*duration/1e9))
		case motionLight, motionVolume:
			kind := "亮度"
			if mode == motionVolume {
				kind = "音量"
			}
			if feedback.Peek() == "" {
				feedback.Set(kind)
			}
			setLevel(kind, min(1, max(-1, -dy/float64(bounds.H))))
		}
		if t.Phase != ui.TouchEnded {
			return
		}
		action := mode
		if chrome.swipe != nil && action != motionSkip {
			chrome.swipe(ui.Touch{Phase: ui.TouchCanceled, ID: id})
		}
		stop(&hold)
		if action == motionFast {
			chrome.boost(false)
		}
		mode = motionBlocked
		hideFeedback()
		switch action {
		case motionTap:
			if paired {
				onDouble()
				return
			}
			tapStep = 0
			if !chrome.short && !chrome.gestures.DisableDoubleSeek && jump != nil && canSeek() {
				tapStep = pictureTapZone(t.StartX, bounds.W) * 10
			}
			if pauseOnSingle() && tapStep == 0 {
				togglePlay()
				return
			}
			last = ui.Point{X: t.X, Y: t.Y}
			timeout := 300 * time.Millisecond
			if chrome.short {
				timeout = 280 * time.Millisecond
			}
			tap = view.After(timeout, func() {
				tap = nil
				if !blocked() {
					if pauseOnSingle() {
						togglePlay()
					} else {
						toggleControls()
					}
				}
			})
		case motionSeek:
			if target != start {
				progress.Set(target)
				seek()
			}
			endSeekPreview()
		case motionSkip:
			chrome.swipe(t)
		case motionFullscreen:
			full := a.fullscreen.Peek()
			if next := swipeFullscreen(full, dy); next != full {
				a.setVideoFullscreen(next)
			} else if !full && dy > 72 {
				a.androidPlaybackBack(chrome.picking)
			}
		case motionFast:
			feedback.Set("")
		}
	})
	ui.Show(func() bool { return feedback.Get() != "" }, func() {
		ui.Box().PassThrough(true).Style(videoOverlay, s.Align(s.Center), s.Justify(s.Center)).Children(func() {
			ui.Column().PassThrough(true).Style(s.Align(s.Center), s.Gap(8), s.Background(s.RGBA(0, 0, 0, .78)), s.Radius(12), s.Padding(12, 16)).Children(func() {
				ui.Text(feedback.Get).PassThrough(true).Style(s.TextColor(videoInk), s.FontWeight(s.Bold), s.FontSize(15))
				ui.Show(func() bool { return preview.Get() >= 0 }, func() {
					ui.ProgressBar(preview).Label("手势进度预览").PassThrough(true).Style(s.Width(168), s.Height(4), s.TextColor(videoAccent))
				})
			})
		})
	})
}
