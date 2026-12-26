package main

import (
	"github.com/egoist/mygo/ui"
	"runtime"
)

// Only used to recognize saved entries from before the TVBox migration.
const shortDramaSource = "short-drama"

func (a *app) shortDramaPage() {
	content := func() { a.siteCatalog("短剧", "/api/duanju", true) }
	if runtime.GOOS == "android" {
		a.mobileBrowseShell("短剧", content)
		return
	}
	content()
}

func (a *app) shortDramaHotShelf() {
	homeOptional(a, "/api/duanju/recommends", func(items []searchResult) {
		if len(items) == 0 {
			return
		}
		ui.Text("更多短剧").Style(titleStyle)
		mediaGrid(items[:min(12, len(items))], a.shortCard)
	})
}

func (a *app) retiredDrama() {
	ui.Text("原短剧来源已停用，请在 TVBox 短剧中重新选片。").Style(mutedStyle)
	ui.Button("浏览短剧").Style(touchStyle).OnClick(func() { a.router.Push("/short-drama") })
}
