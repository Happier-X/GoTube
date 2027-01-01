package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type seekFrameReader func(context.Context, time.Duration) image.Image

func seekFrameTime(duration time.Duration, slider, swipe float64) time.Duration {
	if swipe >= 0 {
		slider = swipe
	}
	if duration <= 0 || !(slider >= 0 && slider <= 1) {
		return -1
	}
	return min(duration-1, time.Duration(float64(duration)*slider)).Truncate(3 * time.Second)
}

func decodeSeekFrame(data []byte) image.Image {
	if len(data) > 48<<10 {
		return nil
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 240 || cfg.Height > 136 {
		return nil
	}
	img, _ := jpeg.Decode(bytes.NewReader(data))
	return img
}

// Only hand the decoder an existing progressive relay or a new one using
// the same public HTTPS transport. Never unwrap a site proxy or local file.
func phoneSeekReader(source, proxy string) seekFrameReader {
	relay := source
	if !subtitleRelayURL(source) {
		if !cmsMediaURL(source) || dashManifest(source) || strings.Contains(strings.ToLower(source), ".m3u8") {
			return nil
		}
		relay = ""
	}
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	// Invocations are serialized by phoneSeekFrames.
	return func(ctx context.Context, at time.Duration) image.Image {
		if relay == "" {
			client := playbackHTTP(proxy, true, false)
			relay, _ = openLiveRelay(life, client, source, nil)
		}
		if !subtitleRelayURL(relay) || ctx.Err() != nil {
			return nil
		}
		var result struct{ JPEG []byte }
		args := map[string]any{"url": relay, "us": at.Microseconds()}
		if mygo.Native(moonAndroidPlugin).Call(ctx, "seekFrame", args, &result) != nil {
			return nil
		}
		return decodeSeekFrame(result.JPEG)
	}
}

type seekFrameEntry struct {
	at     time.Duration
	bitmap *ui.Bitmap
}

type seekFrameCache []seekFrameEntry

func (c seekFrameCache) lookup(at time.Duration) *ui.Bitmap {
	for _, entry := range c {
		if entry.at == at {
			return entry.bitmap
		}
	}
	return nil
}

func (c *seekFrameCache) put(at time.Duration, bitmap *ui.Bitmap) {
	if len(*c) == 6 {
		copy(*c, (*c)[1:])
		*c = (*c)[:5]
	}
	*c = append(*c, seekFrameEntry{at, bitmap})
}

func phoneSeekFrames(read seekFrameReader, frame ui.Element, target func() time.Duration) {
	view := ui.Current()
	size := frame.Size()
	shown := ui.NewSignal[*ui.Bitmap](nil)
	var cache seekFrameCache
	var timer func()
	var busy, closed bool
	var failures int
	var cancel context.CancelFunc
	latest := time.Duration(-1)
	ui.OnCleanup(func() {
		closed = true
		if timer != nil {
			timer()
		}
		if cancel != nil {
			cancel()
		}
	})
	// Sample the latest target, never queue individual move events.
	var schedule func()
	schedule = func() {
		if busy || timer != nil || latest < 0 || failures >= 2 || cache.lookup(latest) != nil {
			return
		}
		timer = view.After(200*time.Millisecond, func() {
			timer = nil
			at := latest
			if at < 0 || cache.lookup(at) != nil {
				return
			}
			busy = true
			ctx, stop := context.WithTimeout(context.Background(), 3500*time.Millisecond)
			cancel = stop
			go func() {
				img := read(ctx, at)
				view.Post(func() {
					defer stop()
					if closed {
						return
					}
					busy, cancel = false, nil
					if ctx.Err() != context.Canceled {
						if img == nil {
							failures++
						} else {
							failures = 0
							cache.put(at, ui.NewBitmap(img))
							if latest == at {
								shown.Set(cache.lookup(at))
							}
						}
					}
					schedule()
				})
			}()
		})
	}
	ui.Watch(target, func(at, _ time.Duration) {
		latest = at
		shown.Set(cache.lookup(at))
		if at < 0 {
			if timer != nil {
				timer()
				timer = nil
			}
			if cancel != nil {
				cancel()
			}
			return
		}
		schedule()
	})
	ui.Show(func() bool { return shown.Get() != nil }, func() {
		ui.Image(func() ui.ImageSource { return shown.Get() }).PassThrough(true).Style(
			s.Position(s.Absolute), s.Radius(6), s.Background(s.Hex("#1a1a1a")), s.Dynamic(func() s.Attr {
				box := size.Get()
				h := min(float32(81), max(float32(0), box.Height/2-44), box.Width*9/16)
				w := h * 16 / 9
				return s.Of(s.Width(w), s.Height(h), s.Top(box.Height/2-h-38), s.Left((box.Width-w)/2))
			}))
	})
}
