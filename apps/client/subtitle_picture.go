package main

import (
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The shared embeddedCaption callback carries strings. Keep one immutable
// picture per mounted player and pass only its handle through that callback.
const picturePrefix = "\x00pgs:"

var pictureSerial atomic.Uint64
var pictureFrames sync.Map

type subtitleFrame struct {
	key string
	pic *media.SubtitlePicture
}

func (f *subtitleFrame) show(pic *media.SubtitlePicture) string {
	if f.pic != pic {
		if f.key != "" {
			pictureFrames.Delete(f.key)
		}
		f.pic, f.key = pic, ""
		if pic != nil {
			f.key = picturePrefix + strconv.FormatUint(pictureSerial.Add(1), 10)
			pictureFrames.Store(f.key, pic)
		}
	}
	return f.key
}

func captionPicture(text string) (*media.SubtitlePicture, bool) {
	if !strings.HasPrefix(text, picturePrefix) {
		return nil, false
	}
	value, _ := pictureFrames.Load(text)
	pic, _ := value.(*media.SubtitlePicture)
	return pic, true
}

func phonePicture(pic *media.SubtitlePicture) {
	if pic == nil {
		return
	}
	layer := ui.Box().PassThrough(true).Style(videoOverlay)
	size := layer.Size()
	layer.Children(func() {
		for _, part := range pic.Parts {
			bitmap := ui.NewBitmap(part.Image)
			ui.Image(func() ui.ImageSource { return bitmap }).PassThrough(true).Style(s.Position(s.Absolute), s.Dynamic(func() s.Attr {
				box := size.Get()
				w, h := float32(pic.W), float32(pic.H)
				scale := min(box.Width/w, box.Height/h)
				return s.Of(s.Left((box.Width-w*scale)/2+float32(part.X)*scale), s.Top((box.Height-h*scale)/2+float32(part.Y)*scale),
					s.Width(float32(part.Image.Rect.Dx())*scale), s.Height(float32(part.Image.Rect.Dy())*scale))
			}))
		}
	})
}
