package main

import (
	"context"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func (a *app) dpPage() {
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
			m.dpCatalog(a.router.Back)
		}, m.task.feedback)
	})
}

func (m *vodManager) dpCommentTools(c *dpClient, stream *dpStream, comments *vodComments, lookup tvbox.OnlineSubQuery) {
	m.commentToolsWithFeed(comments, lookup, stream.Danmaku, func(ctx context.Context) (commentBatch, error) {
		return c.comments(ctx, stream.Danmaku)
	})
}
