package main

import (
	"context"
	"time"

	"github.com/egoist/mygo/ui"
)

func preloadNetworkAllowed(ctx context.Context) bool { return desktopPreloadAllowed(ctx) }

// A Windows WebView retains its page while detached. Only place it on the
// surface after a successful handoff. No second visible video is needed.
func (p *platformPlayer) stagePlayback() { p.staging = true }

func (p *platformPlayer) stageReady(st platformVideoState) bool {
	if !st.Ready || st.Duration <= 0 || st.Position < 0 || st.Position > time.Second || st.Playing || st.Ended || st.Error != "" {
		return false
	}
	sample := p.mediaBuffer()
	return !sample.waiting && sample.end >= min(st.Position+2*time.Second, st.Duration)
}

// Scope network observations to the player that requested preloading.
// The synchronous IP Helper query runs off the UI thread.
func (a *app) watchDesktopPreload() {
	allowed := ui.NewSignal(false)
	a.preloadWifi = allowed
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	view := ui.Current()
	go func() {
		tick := time.NewTicker(3 * time.Second)
		defer tick.Stop()
		for {
			ok := desktopPreloadAllowed(ctx)
			view.Post(func() {
				if ctx.Err() == nil {
					allowed.Set(ok)
				}
			})
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
		}
	}()
}
