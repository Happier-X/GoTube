package main

import (
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var upIcon = ui.MustParseSVG([]byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><path d="M20 12H4m7-7-7 7 7 7" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>`))

func (a *app) subpage(title string, content func()) {
	if runtime.GOOS != "android" {
		content()
		return
	}
	a.androidSubpage(title, content)
}

func (a *app) androidSubpage(title string, content func()) {
	// MyGo already lays out the window inside the status bar, cutout and IME.
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
			ui.Row().Style(rowStyle, s.MinHeight(56), s.Padding(0, 12), s.Shrink(0), s.Background(s.Palette.Surface)).Children(func() {
				ui.ButtonBase().Label("返回上一级").KeepFocus().
					Style(s.Width(48), s.Height(48), s.Shrink(0), s.Align(s.Center), s.Justify(s.Center)).
					OnClick(a.androidBack).Children(func() {
					ui.Icon(upIcon).Style(s.Width(24), s.Height(24), s.TextColor(s.Palette.Text))
				})
				ui.Text(title).Style(titleStyle, s.SingleLine(true), s.Grow(1), s.MinWidth(0))
			})
		})
		ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(content)
	})
}

func (a *app) androidBack() {
	if a.fullscreen != nil && a.fullscreen.Peek() {
		if a.exitFullscreen != nil {
			a.exitFullscreen()
		}
		return
	}
	if a.router == nil {
		return
	}
	path := a.router.Path()
	if path == "/" {
		return
	}
	if a.router.CanGoBack() {
		a.router.Back()
		return
	}
	a.router.Replace("/")
}

func (a *app) androidBackShortcut() {
	ui.Show(func() bool { return a.router != nil && a.router.Path() != "/" }, func() {
		ui.Shortcut(0, ui.KeyBack, a.androidBack)
	})
}

func (a *app) contentTitle(title string) {
	if runtime.GOOS != "android" {
		ui.Text(title).Style(titleStyle)
	}
}
