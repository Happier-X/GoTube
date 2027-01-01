// Adapted from MyDouyin ce63a428cf4f app/tv_player.go (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"context"
	"errors"
	"runtime"
	"slices"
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

// A Spider can replace a login placeholder or an expired file ID after
// authorization. Refresh through the original grant, never through a search.
func (p vodProfile) refreshDriveFilm(ctx context.Context, film *vodFilm) (*vodFilm, error) {
	if !film.hit.available(tvbox.NewStore(p.dir).LoadState()) {
		return nil, errWatchSource
	}
	fresh, err := p.film(ctx, film.hit)
	if err != nil {
		return nil, err
	}
	if fresh.hit.item.ID != film.hit.item.ID || fresh.hit.item.Title != film.hit.item.Title {
		return nil, errWatchSource
	}
	fresh.alternatives, fresh.legacySiteKey = film.alternatives, film.legacySiteKey
	return fresh, nil
}

func (request *vodDriveRetry) refresh(ctx context.Context, p vodProfile) (vodCursor, error) {
	c := request.cursor
	fresh, err := p.refreshDriveFilm(ctx, c.film)
	if err != nil {
		return vodCursor{}, err
	}
	old, key := c.episode(), vodLabel(c.episode())
	_, unique := uniqueVODEpisode(c.line(), key)
	var found vodCursor
	for i, line := range fresh.detail.Routes {
		if line.Flag != c.line().Flag {
			continue
		}
		index := slices.Index(line.Episodes, old)
		if index < 0 && unique {
			if ep, ok := uniqueVODEpisode(line, key); ok {
				index = slices.Index(line.Episodes, ep)
			}
		}
		if index >= 0 {
			if found.film != nil {
				return vodCursor{}, errVODDriveEpisode
			}
			found = vodCursor{fresh, i, index}
		}
	}
	if found.film == nil {
		return vodCursor{}, errVODDriveEpisode
	}
	return found, nil
}

var errVODDriveEpisode = errors.New("网盘分集已变化，无法确认原集，请重新选集")

// An empty route has no episode identity. Match the complete flag (including
// #suffixes), never the provider alias, the old index or a default route.
func driveRouteIndex(routes []tvbox.PlayRoute, flag string) int {
	index := -1
	for i, r := range routes {
		if r.Flag == flag {
			if index >= 0 || len(r.Episodes) == 0 {
				return -1
			}
			index = i
		}
	}
	return index
}

// Bound to the selected route's UI lifetime. Switching away and back creates
// a new task, so even a late confirmation for the same flag is discarded.
func (m *vodManager) driveRoutePanel(detail *ui.Signal[*vodFilm], route *ui.Signal[int], file *ui.Signal[string], home driveShare) {
	d := detail.Peek()
	selected := route.Peek()
	line := d.detail.Routes[selected]
	if d.hit.source.page.site.Type != tvbox.SiteSpider || len(line.Episodes) > 0 {
		if home.link != "" {
			m.task.a.driveTargetButtons(home, false, func() bool {
				return !m.task.busy.Peek() && detail.Peek() == d && route.Peek() == selected
			}, file)
		}
		return
	}
	t := m.task.a.task()
	flag := line.Flag
	client := m.profile.api
	current := func() bool {
		return t.ctx.Err() == nil && m.task.ctx.Err() == nil && !m.task.busy.Peek() &&
			client != nil && t.a.api == client && client.currentToken() != "" &&
			detail.Peek() == d && route.Peek() == selected && file.Peek() == "" &&
			m.state.Peek() != nil && d.hit.available(*m.state.Peek())
	}
	allowed := func() bool { return !t.busy.Peek() && current() }
	view := ui.Current()
	refresh := func() {
		if !allowed() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 25*time.Second)
		go func() {
			fresh, err := m.profile.refreshDriveFilm(ctx, d)
			view.Post(func() {
				defer cancel()
				if t.ctx.Err() != nil {
					return
				}
				t.busy.Set(false)
				if !current() {
					return
				}
				if ctx.Err() != nil {
					t.status.Set("刷新分集超时，请重试")
					return
				}
				if err != nil {
					t.status.Set(err.Error())
					return
				}
				i := driveRouteIndex(fresh.detail.Routes, flag)
				if i < 0 {
					t.status.Set("未找到当前线路的分集，请核对网盘授权后重试")
					return
				}
				detail.Set(fresh)
				route.Set(i)
			})
		}()
	}
	if home.link != "" {
		t.a.driveTargetActions(home, false, allowed, file, refresh)
	}
	m.vodConfigCenter(d.hit.source.sel, firstNonempty(home.provider, flag), nil)
	ui.Button("已完成授权，刷新分集").Style(touchStyle).Disabled(t.busy).OnClick(refresh)
	t.feedback()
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
		resume := func(next vodCursor) {
			if !allowed() {
				return
			}
			// Consume before dispatch so repeated completion events cannot re-enter.
			pending.Set(nil)
			play(next, request.at)
		}
		retry := func() {
			if !allowed() {
				return
			}
			if c.film.hit.source.page.site.Type != tvbox.SiteSpider {
				resume(c)
				return
			}
			m.run(25*time.Second, func(ctx context.Context) (func(), error) {
				next, err := request.refresh(ctx, m.profile)
				return func() {
					if ctx.Err() == nil {
						resume(next)
					}
				}, err
			})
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
