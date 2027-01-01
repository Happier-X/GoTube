package main

import (
	"bytes"
	"github.com/egoist/mygo/ui"
	"image"
	"image/png"
	"testing"
	"time"
)

func TestBoxTextSwitch(t *testing.T) {
	c := libraryChrome("film")
	c.textMenu = ui.NewSignal[*boxTextMenu](nil)
	c.recorder = &vodRecorder{}
	c.recorder.rememberSubtitle("media3:" + trackKey("英文 (SRT)"))
	var receive func([]byte)
	var sent []int
	off := false
	tt := newTestUI(t, func() {
		attach := watchBoxText(&c, 7, func(op string, arg any) {
			if op == "textSelect" {
				sent = append(sent, arg.(map[string]int)["index"])
			}
		}, func(f func([]byte)) func() { receive = f; return func() { off = true } })
		attach()
		ui.Column().Children(func() { boxTextButtons(c.textMenu) })
	}, 420, 640)
	push := func(msg string) { receive([]byte(msg)); tt.Advance(time.Millisecond) }
	push(`{"id":9,"serial":99,"revision":1,"tracks":[]}`)
	if c.textMenu.Peek() != nil {
		t.Fatal("preloader published a menu")
	}
	push(`{"id":7,"serial":1,"revision":1,"tracks":[{"label":"国语","default":true},{"label":"English (ASS)"}]}`)
	m := c.textMenu.Peek()
	if m == nil || !tt.HasText("内嵌字幕") || m.selected.Peek() != 1 || sent[0] != 1 {
		t.Fatal("restore", sent)
	}
	push(`{"id":7,"serial":2,"revision":1,"choice":1,"text":"hello"}`)
	if c.embeddedCaption(0) != "hello" {
		t.Fatal("missing cue")
	}
	m.pick(0)
	push(`{"id":7,"serial":3,"revision":1,"choice":1,"text":"late"}`)
	if c.embeddedCaption(0) != "" || sent[1] != 0 {
		t.Fatal("stale cue", sent)
	}
	push(`{"id":7,"serial":4,"revision":1,"choice":2,"text":"你好"}`)
	if c.embeddedCaption(0) != "你好" {
		t.Fatal("selection")
	}
	c.subtitles.Set([]subtitleCue{{text: "external"}})
	tt.Advance(time.Millisecond)
	if c.embeddedCaption(0) != "" || sent[len(sent)-1] != -1 {
		t.Fatal("external did not take precedence", sent)
	}
	m.pick(-1)
	push(`{"id":7,"serial":5,"revision":2,"tracks":[{"label":"国语","default":true}]}`)
	if c.textMenu.Peek().selected.Peek() != -1 || c.recorder.subtitleChoice() != "off" {
		t.Fatal("off ignored")
	}
	m.pick(0)
	if c.recorder.subtitleChoice() != "off" {
		t.Fatal("old choice applied")
	}
	tt.Close()
	if !off || c.textMenu.Peek() != nil {
		t.Fatal("leaked menu")
	}
}
func TestBoxTextPicture(t *testing.T) {
	var out bytes.Buffer
	if err := png.Encode(&out, image.NewRGBA(image.Rect(0, 0, 80, 12))); err != nil {
		t.Fatal(err)
	}
	e := boxTextEvent{Image: out.Bytes(), Width: 1920, Height: 1080, X: .25, Y: .9, Scale: .5}
	pic := boxTextPicture(e)
	if pic == nil || pic.W != 160 || pic.H != 90 || pic.Parts[0].X != 40 || pic.Parts[0].Y != 78 {
		t.Fatal(pic)
	}
	e.Image = make([]byte, 262145)
	if boxTextPicture(e) != nil {
		t.Fatal("oversized image")
	}
	if boxTextIndex("", []boxTextTrack{{Label: "eng"}, {Label: "zh", Default: true}}) != 1 {
		t.Fatal("default track")
	}
}
