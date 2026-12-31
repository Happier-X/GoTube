// Adapted from MyDouyin ce63a428cf4f app/tv_player.go (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"errors"
	"runtime"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

// Keep this request scoped to the failed selection. A new play attempt gets a
// fresh pointer even if it failed on precisely the same share and episode.
type vodDriveRetry struct {
	cursor vodCursor
	at     time.Duration
	target driveShare
	share  bool
}

func newVODDriveRetry(c vodCursor, seconds int64, err error) *vodDriveRetry {
	if err == nil || c.film == nil {
		return nil
	}
	req := &vodDriveRetry{cursor: c, at: time.Duration(max(0, seconds)) * time.Second}
	if errors.As(err, &req.target) {
		share, ok := parseDriveShare(req.target.link)
		if !ok || share != req.target {
			return nil
		}
		req.share = true
		return req
	}
	if !errors.Is(err, errVODParse) && !errors.Is(err, errVODExhausted) {
		return nil
	}
	if raw, _ := splitInlineHeaders(c.episode().URL); raw != "" {
		if target, ok := parseDriveShare(raw); ok {
			req.target, req.share = target, true
			return req
		}
	}
	if home, ok := driveHomeForLine(c.line().Flag); ok {
		req.target = home
		return req
	}
	// A provider without a dedicated companion may have an authorized action
	// center. Never turn an arbitrary flag or plugin message into a login URL.
	if sel := c.film.hit.source.sel; sel != nil && sel.cfg != nil && (tvbox.NetdiskLine(c.line().Flag) || c.film.hit.source.page.site.Type == tvbox.SiteSpider) {
		for _, site := range sel.cfg.Sites {
			if tvbox.IsConfigCenterSite(site) {
				return req
			}
		}
	}
	return nil
}

func (m *vodManager) driveRetryPanel(pending *ui.Signal[*vodDriveRetry], file *ui.Signal[string], current func(vodCursor) bool, play func(vodCursor, time.Duration)) {
	t := m.task
	ui.Dynamic(func() {
		request := pending.Get()
		if request == nil {
			return
		}
		client := t.a.api
		c := request.cursor
		mounted := true
		ui.OnCleanup(func() { mounted = false })
		allowed := func() bool {
			return mounted && t.ctx.Err() == nil && !t.busy.Peek() && t.a.api == client && client != nil && client.currentToken() != "" && file.Peek() == "" && pending.Peek() == request && current(c) && m.state.Peek() != nil && c.film.hit.available(*m.state.Peek())
		}
		retry := func() {
			if !allowed() {
				return
			}
			// Consume before dispatch so repeated completion events cannot re-enter.
			pending.Set(nil)
			play(c, request.at)
		}
		ui.Text("网盘登录后重试 · " + watchText(c.episode().Name)).Style(titleStyle)
		ui.Text("完成登录或配置后确认，将从原进度重试本集一次。网页登录信息仅限官网使用。").Style(mutedStyle)
		if request.share {
			ui.Text("打开分享时会一并发送链接内的提取码。").Style(mutedStyle)
		}
		target := request.target
		if target.link != "" {
			t.a.driveTargetActions(target, request.share, allowed, file, retry)
			if runtime.GOOS == "windows" {
				t.a.pickDriveFileButton(file)
			}
		}
		m.vodConfigCenter(c.film.hit.source.sel, firstNonempty(target.provider, c.line().Flag), retry)
		ui.Button("重试本集").Style(touchStyle).Disabled(t.busy).OnClick(retry)
		ui.Button("取消重试").Style(touchStyle).OnClick(func() { pending.Set(nil); t.status.Set("") })
	})
}
