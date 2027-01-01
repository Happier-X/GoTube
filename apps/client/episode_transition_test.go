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

func TestEpisodeCapture(t *testing.T) {
	frame := func(width int) []byte {
		var data bytes.Buffer
		if err := jpeg.Encode(&data, image.NewRGBA(image.Rect(0, 0, width, 64)), nil); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	want := frame(960)
	for _, invalid := range [][]byte{nil, []byte("invalid"), frame(961), append(bytes.Clone(want), make([]byte, 512<<10)...)} {
		if got := beginEpisodeCapture(t.Context(), func(context.Context) []byte { return invalid })(); got != nil {
			t.Fatal("invalid frame accepted")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if beginEpisodeCapture(ctx, func(context.Context) []byte { return want })() != nil {
		t.Fatal("frame escaped cancellation")
	}
	// A slow URL lookup must not discard an earlier successful capture.
	good := beginEpisodeCapture(t.Context(), func(context.Context) []byte { return want })
	release := make(chan struct{})
	defer close(release)
	stuck := beginEpisodeCapture(t.Context(), func(context.Context) []byte { <-release; return want })
	if stuck() != nil {
		t.Fatal("late frame accepted")
	}
	if !bytes.Equal(good(), want) {
		t.Fatal("lost frame during lookup")
	}
}

func TestEpisodeFrameBinding(t *testing.T) {
	slot := &episodeFrame{}
	p, q := &platformPlayer{}, &platformPlayer{}
	first := newTestUI(t, func() { slot.bind(p, func() {}) }, 320, 240)
	second := newTestUI(t, func() { slot.bind(q, func() {}) }, 320, 240)
	first.Close()
	if slot.player != q || slot.pause == nil {
		t.Fatal("old cleanup removed current player")
	}
	second.Close()
	if slot.player != nil || slot.pause != nil {
		t.Fatal("retained unmounted player")
	}
}

func TestVODPromoteWhileBuffering(t *testing.T) {
	now := time.Now()
	c := vodCursor{watchFilm(), 0, 1}
	a := &app{api: &apiClient{}, preloadWifi: ui.NewSignal(true)}
	p := &preparedEpisode{client: a.api, media: "https://cdn.example/video.mp4", player: &platformPlayer{}, readyBy: now.Add(time.Second), expires: now.Add(time.Minute)}
	p.vod = &vodStage{cursor: c, video: &libraryPlayback{media: p.media}}
	if p.canContinueVOD(p.readyBy) {
		t.Fatal("took stalled stage")
	}
	for _, bad := range []platformVideoState{{Playing: true}, {Ended: true}, {Error: "failed"}} {
		p.state = bad
		if p.canContinueVOD(now) {
			t.Fatal("took invalid stage", bad)
		}
	}
	p.state = platformVideoState{}
	b := episodeBuffer{target: c.index, staged: ui.NewSignal(p)}
	if b.takeVOD(a, c) != p || b.takeVOD(a, c) != nil {
		t.Fatal("loading player should transfer exactly once")
	}
}
