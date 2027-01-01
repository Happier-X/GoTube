package main

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestSeekFrameCoalescesMoves(t *testing.T) {
	target := ui.NewSignal(time.Duration(-1))
	requests := make(chan time.Duration, 2)
	tt := newTestUI(t, func() {
		frame := ui.Box()
		frame.Children(func() {
			phoneSeekFrames(func(ctx context.Context, at time.Duration) image.Image {
				requests <- at
				<-ctx.Done()
				return nil
			}, frame, target.Get)
		})
	}, 390, 220)
	defer tt.Close()
	target.Set(time.Second)
	tt.Advance(50 * time.Millisecond)
	target.Set(-1)
	tt.Advance(time.Second)
	target.Set(3 * time.Second)
	tt.Advance(70 * time.Millisecond)
	target.Set(9 * time.Second)
	tt.Advance(210 * time.Millisecond)
	select {
	case got := <-requests:
		if got != 9*time.Second {
			t.Fatalf("stale target %v", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing preview request")
	}
	target.Set(-1)
	tt.Advance(time.Millisecond)
}

func TestSeekFrameTime(t *testing.T) {
	for _, tc := range []struct {
		slider, swipe float64
		want          time.Duration
	}{
		{.5, -1, 30 * time.Second}, {.5, .25, 15 * time.Second}, {1, -1, 57 * time.Second}, {.6, 0, 0}, {1.1, -1, -1},
	} {
		if got := seekFrameTime(time.Minute, tc.slider, tc.swipe); got != tc.want {
			t.Errorf("%+v got %v", tc, got)
		}
	}
}

func TestSeekFrameLimits(t *testing.T) {
	var cache seekFrameCache
	for i := range 7 {
		cache.put(time.Duration(i), ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 1, 1))))
	}
	if len(cache) != 6 || cache.lookup(0) != nil || cache.lookup(6) == nil {
		t.Fatal("cache eviction")
	}
	for _, width := range []int{240, 241} {
		var out bytes.Buffer
		if err := jpeg.Encode(&out, image.NewGray(image.Rect(0, 0, width, 136)), nil); err != nil {
			t.Fatal(err)
		}
		if (decodeSeekFrame(out.Bytes()) != nil) != (width == 240) {
			t.Fatal(width)
		}
		if decodeSeekFrame(append(out.Bytes(), make([]byte, 48<<10)...)) != nil {
			t.Fatal("oversize payload")
		}
	}
}

func TestSeekFrameRejectSource(t *testing.T) {
	for _, source := range []string{"file:///tmp/movie.mp4", "http://127.0.0.1:1234/other", "https://192.168.1.1/movie.mp4", "https://example.com/a.m3u8", "https://example.com/a.mpd"} {
		if phoneSeekReader(source, "") != nil {
			t.Fatal(source)
		}
	}
}
