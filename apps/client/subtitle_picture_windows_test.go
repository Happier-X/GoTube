package main

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestPGSPicturePlayback(t *testing.T) {
	red := color.RGBA{255, 0, 0, 255}
	img := image.NewRGBA(image.Rect(0, 0, 20, 10))
	draw.Draw(img, img.Bounds(), image.NewUniform(red), image.Point{}, draw.Src)
	pic := &media.SubtitlePicture{W: 160, H: 90, Parts: []media.SubtitlePart{{X: 70, Y: 70, Image: img}}}
	var frame subtitleFrame
	defer frame.show(nil)
	key := frame.show(pic)
	got, ok := captionPicture(key)
	if !ok || got != pic || key != frame.show(pic) {
		t.Fatal("unstable picture handle")
	}
	update := pictureUpdate(got, nil)
	if len(update.Parts) != 1 || update.Parts[0].Y != 70 || pictureUpdate(got, got) != nil || pictureUpdate(nil, got) == nil {
		t.Fatal("picture update/clear")
	}
	decoded, err := png.Decode(bytes.NewReader(update.Parts[0].PNG))
	if err != nil || color.RGBAModel.Convert(decoded.At(10, 5)) != red {
		t.Fatal("PNG", err)
	}

	state := ui.NewSignal(platformVideoState{Position: time.Second})
	delay := ui.NewSignal(int64(0))
	chrome := androidPlayback{subtitles: ui.NewSignalFunc([]subtitleCue{}, nil), subtitleDelay: delay, embeddedCaption: func(ms int64) string {
		if ms >= 1000 {
			return key
		}
		return ""
	}}
	tt := newTestUI(t, func() {
		ui.Box().Style(s.Width(320), s.Height(240)).Children(func() { phoneSubtitles(chrome, state) })
	}, 320, 240)
	defer tt.Close()
	tt.Advance(time.Second)
	if c := tt.Image().RGBAAt(160, 180); c != red {
		t.Fatal("letterboxed picture", c, tt.Texts())
	}
	delay.Set(500)
	tt.Advance(time.Second)
	if tt.Image().RGBAAt(160, 180) == red {
		t.Fatal("stale picture after delay")
	}
	frame.show(nil)
	if stale, _ := captionPicture(key); stale != nil {
		t.Fatal("stale handle")
	}
}
