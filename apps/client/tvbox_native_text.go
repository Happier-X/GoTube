package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

type boxTextTrack struct {
	Label   string
	Default bool
}

type boxTextEvent struct {
	ID, Revision, Choice int
	Serial               int64
	Tracks               []boxTextTrack
	Text                 string
	Image                []byte
	Width, Height        int
	X, Y, Scale          float64
}

type boxTextMenu struct {
	tracks   []boxTextTrack
	selected *ui.Signal[int]
	pick     func(int)
}

func boxTextIndex(key string, tracks []boxTextTrack) int {
	if key == "off" {
		return -1
	}
	if pref, ok := strings.CutPrefix(key, "media3:"); ok {
		if i := preferredTrack(pref, tracks, func(t boxTextTrack) string { return t.Label }); i >= 0 {
			return i
		}
	}
	for i, t := range tracks {
		if t.Default {
			return i
		}
	}
	return -1
}

// Limit decoded memory independently of the native PNG encoder.
func boxTextPicture(e boxTextEvent) *media.SubtitlePicture {
	if len(e.Image) > 262144 || e.Width <= 0 || e.Height <= 0 || e.Width > 32768 || e.Height > 32768 || e.Scale <= 0 || e.Scale > 1 {
		return nil
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(e.Image))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 2097152/cfg.Height {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(e.Image))
	if err != nil {
		return nil
	}
	rgba := image.NewRGBA(img.Bounds())
	draw.Draw(rgba, rgba.Bounds(), img, image.Point{}, draw.Src)
	w := int(float64(cfg.Width) / max(.001, e.Scale))
	h := max(cfg.Height, int(float64(w)*float64(e.Height)/float64(e.Width)))
	x, y := int(e.X*float64(w)), int(e.Y*float64(h))
	return &media.SubtitlePicture{W: w, H: h, Parts: []media.SubtitlePart{{X: min(w-cfg.Width, max(0, x)), Y: min(h-cfg.Height, max(0, y)), Image: rgba}}}
}

// The menu belongs to the episode, but every renderer has a different ID.
// Reject events from preloads, previous decoders and previous selections.
func bindBoxText(player any, c *androidPlayback) func() {
	target, ok := player.(interface {
		textTarget() (int, func(string, any))
	})
	if !ok || c.textMenu == nil || c.subtitles == nil || c.embeddedCaption != nil {
		return nil
	}
	id, send := target.textTarget()
	if send == nil {
		return nil
	}
	return watchBoxText(c, id, send, func(receive func([]byte)) func() {
		return mygo.Native(moonAndroidPlugin).On("boxText", receive)
	})
}

func watchBoxText(c *androidPlayback, id int, send func(string, any), subscribe func(func([]byte)) func()) func() {
	view := ui.Current()
	// Live and cached files have no series recorder. Keep a choice through
	// decoder rebuilds without creating an online history entry.
	rec := c.recorder
	if rec == nil {
		rec = new(vodRecorder)
	}
	line := ui.NewSignal("")
	c.embeddedCaption = func(int64) string {
		if len(c.subtitles.Get()) > 0 {
			return ""
		}
		return line.Get()
	}
	var menu *boxTextMenu
	var frame subtitleFrame
	var serial int64
	var revision, choice int
	closed := false
	clear := func() { frame.show(nil); line.Set("") }
	choose := func(index int) {
		choice++
		clear()
		menu.selected.Set(index)
		send("textSelect", map[string]int{"revision": revision, "index": index, "choice": choice})
	}
	ui.Watch(func() bool { return len(c.subtitles.Get()) > 0 }, func(on, _ bool) {
		if on && menu != nil && menu.selected.Peek() >= 0 {
			choose(-1)
		}
	})
	receive := func(raw []byte) {
		var e boxTextEvent
		if closed || json.Unmarshal(raw, &e) != nil || e.ID != id || e.Serial <= serial {
			return
		}
		serial = e.Serial
		if e.Tracks != nil {
			if e.Revision <= revision {
				return
			}
			revision = e.Revision
			m := &boxTextMenu{tracks: e.Tracks, selected: ui.NewSignal(-1)}
			menu = m
			m.pick = func(i int) {
				if closed || c.textMenu.Peek() != m || i < -1 || i >= len(m.tracks) {
					return
				}
				key := "off"
				if i >= 0 {
					key = "media3:" + trackKey(m.tracks[i].Label)
				}
				rec.rememberSubtitle(key)
				c.render.setSubtitle("")
				c.subtitles.Set([]subtitleCue{})
				if c.subtitleDelay != nil {
					c.subtitleDelay.Set(0)
				}
				choose(i)
			}
			key := rec.subtitleChoice()
			i := boxTextIndex(key, m.tracks)
			if len(c.subtitles.Peek()) > 0 || (c.subtitles.Peek() != nil && !strings.HasPrefix(key, "media3:")) {
				i = -1
			}
			if i >= 0 && strings.HasPrefix(key, "media3:") {
				c.subtitles.Set([]subtitleCue{})
			}
			choose(i)
			c.textMenu.Set(m)
			return
		}
		if menu == nil || e.Revision != revision || e.Choice != choice || menu.selected.Peek() < 0 || len(c.subtitles.Peek()) > 0 {
			return
		}
		clear()
		line.Set(truncateRunes(strings.ReplaceAll(e.Text, "\x00", ""), 500))
		if len(e.Image) > 0 {
			go func() {
				pic := boxTextPicture(e)
				if pic != nil {
					view.Post(func() {
						if !closed && serial == e.Serial && choice == e.Choice {
							line.Set(frame.show(pic))
						}
					})
				}
			}()
		}
	}
	off := subscribe(receive)
	ui.OnCleanup(func() {
		closed = true
		off()
		frame.show(nil)
		if menu != nil && c.textMenu.Peek() == menu {
			c.textMenu.Set(nil)
		}
	})
	return func() { send("textAttach", nil) }
}

func boxTextButtons(current *ui.Signal[*boxTextMenu]) {
	ui.Dynamic(func() {
		m := current.Get()
		if m == nil || len(m.tracks) == 0 {
			return
		}
		open := ui.NewSignal(false)
		ui.Button("内嵌字幕").Style(touchStyle).OnClick(func() { open.Set(true) })
		mobile.Sheet(open, mobile.SheetOptions{Label: "内嵌字幕", Detents: []float32{.5, .85}}, func() {
			ui.ScrollView().Style(scrollBodyStyle).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(10)).Children(func() {
					ui.Text("内嵌字幕").Style(titleStyle)
					for i, t := range m.tracks {
						ui.Button(fmt.Sprintf("%d · %s", i+1, t.Label)).Style(touchStyle, s.Width(s.Fill)).Disabled(func() bool { return m.selected.Get() == i }).OnClick(func() { m.pick(i); open.Set(false) })
					}
					ui.Button("关闭内嵌字幕").Style(touchStyle).OnClick(func() { m.pick(-1); open.Set(false) })
				})
			})
		})
	})
}
