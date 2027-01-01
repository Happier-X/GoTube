package main

import (
	"context"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func (a *app) openDPSearch(title string) {
	word := normalizeSearchQuery(title)
	if word == "" {
		a.router.Push("/dongpian")
		return
	}
	a.router.Push("/dongpian?pick=" + a.vodNav.push(vodPageEntry{query: word}))
}

func (a *app) dpSourceAction(title string) {
	if title != "" {
		ui.Button("在懂片帝中查找").Style(touchStyle).OnClick(func() { a.openDPSearch(title) })
	}
}

func (a *app) dpPage() {
	ui.Dynamic(func() {
		var initial string
		if pick := a.vodNav.find(a.router.Query("pick")); pick != nil {
			initial = pick.query
		}
		a.dpPageFor(initial)
	})
}

func (a *app) dpPageFor(initial string) {
	m := a.newVODManager(false)
	if m == nil {
		a.backButton()
		return
	}
	ui.OnCleanup(func() {
		if a.exitFullscreen != nil {
			a.exitFullscreen()
		}
	})
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		ui.Show(func() bool { return m.state.Get() != nil }, func() {
			m.dpCatalog(initial, a.router.Back)
		}, m.task.feedback)
	})
}

func (m *vodManager) dpCommentTools(c *dpClient, stream *dpStream, comments *vodComments, lookup tvbox.OnlineSubQuery) {
	m.commentToolsWithFeed(comments, lookup, stream.Danmaku, func(ctx context.Context) (commentBatch, error) {
		return c.comments(ctx, stream.Danmaku)
	})
}
