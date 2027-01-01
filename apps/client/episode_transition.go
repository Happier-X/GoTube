package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"time"

	"github.com/egoist/mygo/ui"
)

// Each episode owns a different slot. A player replacement invalidates
// pending callbacks without sharing frame data across screens.
type episodeFrame struct {
	player *platformPlayer
	pause  func()
	jpeg   []byte
}

func (f *episodeFrame) bind(p *platformPlayer, pause func()) {
	if f == nil {
		return
	}
	f.player, f.pause = p, pause
	if len(f.jpeg) > 0 {
		p.presentEpisodeFrame(f.jpeg)
		f.jpeg = nil
	}
	ui.OnCleanup(func() {
		if f.player == p {
			f.player = nil
			f.pause = nil
		}
	})
}

// Run alongside resolution. A slow or unavailable capture must not delay
// the switch past the deadline, even if a native bridge ignores cancellation.
func beginEpisodeCapture(parent context.Context, read func(context.Context) []byte) func() []byte {
	ctx, cancel := context.WithTimeout(parent, 400*time.Millisecond)
	result := make(chan []byte, 1)
	// Keep the first result even if URL resolution takes longer than capture.
	// The timeout applies to the native read, not the lifetime of a good JPEG.
	context.AfterFunc(ctx, func() {
		select {
		case result <- nil:
		default:
		}
	})
	go func() {
		data := read(ctx)
		if ctx.Err() != nil || len(data) > 512<<10 {
			data = nil
		}
		if cfg, err := jpeg.DecodeConfig(bytes.NewReader(data)); err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 960 || cfg.Height > 960 {
			data = nil
		}
		select {
		case result <- data:
		default:
		}
	}()
	return func() []byte {
		defer cancel()
		frame := <-result
		if parent.Err() != nil {
			return nil
		}
		return frame
	}
}

type resolvedEpisodeSwitch struct {
	session  *vodRecovery
	video    *libraryPlayback
	prepared *preparedEpisode
	frame    []byte
}
