package main

import (
	"context"
	"regexp"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only the progressive VOD relay issues this URL. Remote sources, adaptive
// streams and staged WebViews keep their existing transport and player.
var mfRoute = regexp.MustCompile(`^http://127\.0\.0\.1:[1-9][0-9]{0,4}/gotube-live/[A-Z2-7]{26}/stream\.mp4$`)

func mfSource(raw string) bool { return mfRoute.MatchString(raw) }

func newForegroundPlayer(win *mygo.Window, source string, tvbox, live bool) (*platformPlayer, error) {
	if !live && mfSource(source) {
		if mf, err := openMFPlayer(source); err == nil {
			p := windowsPlayer(win, source)
			p.native = mf
			p.nativeView = ui.NewSignal(true)
			return p, nil
		}
	}
	return newPlatformPlayer(win, source, tvbox, live)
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
					st, buffer := p.native.snapshot()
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
		pos = q.target
	}
	p.cancel()
	p.native.close()
	p.native = nil
	p.cancel = nil
	if pos > 0 || p.lastNative.Ready {
		p.Seek(pos)
	}
	p.mu.Lock()
	p.bufferState = mediaBuffer{}
	p.mu.Unlock()
}
