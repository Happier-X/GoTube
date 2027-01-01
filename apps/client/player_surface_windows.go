package main

import (
	"context"
	"regexp"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only allow session-bound loopback roots. The server owns all child URLs.
var mfRoute = regexp.MustCompile(`^http://127\.0\.0\.1:[1-9][0-9]{0,4}/gotube-live/[A-Z2-7]{26}/stream\.(mp4|m3u8|mpd)$`)

func mfSource(raw string) bool { return mfRoute.MatchString(raw) }

func newForegroundPlayer(win *mygo.Window, source string, tvbox, live bool) (*platformPlayer, error) {
	if p := nativeForeground(win, source, live); p != nil {
		return p, nil
	}
	return newPlatformPlayer(win, source, tvbox, live)
}

func nativeForeground(win *mygo.Window, source string, live bool) *platformPlayer {
	if !mfSource(source) || live && !isPlaylist(source) {
		return nil
	}
	video := source
	base, split := strings.CutSuffix(source, "stream.mpd")
	if split {
		video = base + "video.mp4"
	}
	mf, err := openMFPlayer(video)
	if err != nil {
		return nil
	}
	p := windowsPlayer(win, source)
	p.native, p.live = mf, live
	if split {
		mf.command("muted", 1)
		p.split, err = openSplitAudio(base + "audio.m4a")
		if err != nil {
			mf.close()
			return nil
		}
	}
	p.nativeView = ui.NewSignal(true)
	return p
}

func (p *platformPlayer) closeSplit() {
	if p.split != nil {
		p.split.close()
		p.split = nil
		p.splitHeld = false
	}
}

func (p *platformPlayer) nativeState() (platformVideoState, mediaBuffer) {
	st, b := p.native.snapshot()
	if p.split != nil && st.Error == "" {
		clock := st
		if p.splitHeld && st.Ready && !st.Ended && !b.waiting {
			clock.Playing = p.native.playing
		}
		ready, err := p.split.sync(clock, b)
		if err != nil {
			p.native.failure = "audio-error"
			return platformVideoState{Error: p.native.failure}, mediaBuffer{}
		}
		if ready && p.splitHeld && clock.Playing {
			p.splitHeld = false
			p.native.command("play", 0)
		}
		if !ready && !st.Ended {
			b.waiting = true
			// Ignore short gaps while MF changes the audio rate, but don't
			// let the picture run away during a sustained audio stall.
			if st.Playing && !p.split.waitingSince.IsZero() && time.Since(p.split.waitingSince) >= 400*time.Millisecond {
				p.native.player.Pause()
				p.splitHeld = true
				st.Playing = false
			}
			if !p.lastNative.Ready {
				st.Ready = false
			}
		}
	}
	return st, b
}

func (p *platformPlayer) surface(frame s.Attr, chrome androidPlayback, state *ui.Signal[platformVideoState]) {
	if p.nativeView == nil {
		ui.WebView(p.web).Style(frame)
		return
	}
	ui.Dynamic(func() {
		if !p.nativeView.Get() {
			ui.WebView(p.web).Style(frame)
			return
		}
		ui.Box().Style(frame, s.Background(s.RGBA(0, 0, 0, 1))).Children(func() {
			ui.Video(p.native.player).Fit(ui.Contain).Style(videoOverlay)
			if chrome.subtitles != nil {
				phoneSubtitles(chrome, state)
			}
		})
	})
}

// MyGo drives frame presentation and audio on the same media clock. Sample
// that clock for subtitles, progress and recovery, never advance it on a timer.
func (p *platformPlayer) watchNative(ctx context.Context) {
	go func() {
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-p.captures:
				// The native GPU texture has no JPEG capture API.
				req.result <- nil
			case <-tick.C:
				p.win.Update(func() {
					if ctx.Err() != nil || p.native == nil {
						return
					}
					st, buffer := p.nativeState()
					if st.Error != "" {
						p.useWeb()
						return
					}
					p.mu.Lock()
					p.bufferState = buffer
					p.mu.Unlock()
					if st.Ready {
						p.lastNative = st
					}
					p.receive(st)
				})
			}
		}
	}()
}

func (p *platformPlayer) useWeb() {
	if p.native == nil || p.receive == nil {
		return
	}
	if err := p.openWeb(); err != nil {
		if p.native.failure == "" {
			return
		}
		p.cancel()
		p.closeSplit()
		p.native.close()
		p.receive(platformVideoState{Error: "decode-error"})
		return
	}
	p.retireNative()
	p.nativeView.Set(false)
	p.OnState(p.receive)
}

func (p *platformPlayer) retireNative() {
	pos := p.lastNative.Position
	if q := p.native.seek; q != nil {
		pos = max(q.shown, q.target)
	}
	p.cancel()
	p.closeSplit()
	p.native.close()
	p.native = nil
	p.cancel = nil
	if !p.live && (pos > 0 || p.lastNative.Ready) {
		p.Seek(pos)
	}
	p.mu.Lock()
	p.bufferState = mediaBuffer{}
	p.mu.Unlock()
}
