package main

import (
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func liveStreamDialog(open *ui.Signal[bool], snapshot func() liveStreamInfo) {
	ui.Dialog(open, func(panel ui.Element) {
		ctx := ui.Current()
		details := ui.NewSignal(snapshot().text())
		var refresh func()
		var cancel func()
		refresh = func() {
			details.Set(snapshot().text())
			cancel = ctx.After(time.Second, refresh)
		}
		cancel = ctx.After(time.Second, refresh)
		ui.OnCleanup(func() { cancel() })
		panel.Style(s.Width(420), s.MaxWidth(s.Fill), s.Height(440), s.MaxHeight(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
			ui.Row().Style(rowStyle).Children(func() {
				ui.Text("直播信息").Style(titleStyle, s.Grow(1))
				ui.Button("关闭").Style(touchStyle).OnClick(func() { open.Set(false) })
			})
			vodScroll(func() { ui.Text(details).Style(s.FontSize(14), s.Width(s.Fill)) })
		})
	})
}
