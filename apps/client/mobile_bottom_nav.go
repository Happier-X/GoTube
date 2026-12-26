package main

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var homeGlyph = playbackIcon("M3 10l9-7 9 7v11h-6v-7H9v7H3z")

func (a *app) phoneBottomNav(active string) {
	ui.Row().Label("底部导航").Style(rowStyle, s.Height(60), s.Gap(0), s.Shrink(0), s.Background(s.Palette.Surface)).Children(func() {
		for _, tab := range []struct {
			label, path string
			icon        *ui.SVG
		}{
			{"首页", "/", homeGlyph}, {"我的", "/me", accountGlyph}, {"设置", "/settings", settingsGlyph},
		} {
			selected := tab.path == active
			color := s.Palette.TextMuted
			if selected {
				color = s.Palette.Accent
			}
			ui.ButtonBase().Label(tab.label).AccessSelected(func() bool { return selected }).Style(equalCellStyle, s.Height(60), s.Align(s.Center), s.Justify(s.Center)).OnClick(func() {
				if a.router.Path() != tab.path {
					a.router.Replace(tab.path)
				}
			}).Children(func() {
				ui.Column().Style(s.Align(s.Center), s.Gap(3)).Children(func() {
					ui.Box().Style(s.Width(22), s.Height(22)).Children(func() {
						ui.Icon(tab.icon).Style(s.Width(22), s.Height(22), s.TextColor(color))
						ui.Dynamic(func() {
							switch tab.path {
							case "/me":
								if a.unread == nil || !a.mobileConfig.Get().hasInbox() || a.unread.Get() < 1 {
									return
								}
							case "/settings":
								if a.pendingUpdate() == "" {
									return
								}
							default:
								return
							}
							ui.Box().PassThrough(true).Label(tab.label+"提醒").Style(s.Position(s.Absolute), s.Top(0), s.Right(-5), s.Width(7), s.Height(7), s.Radius(4), s.Background(s.Hex("#ff4353")))
						})
					})
					ui.Text(tab.label).Style(s.FontSize(12), s.TextColor(color))
				})
			})
		}
	})
}
