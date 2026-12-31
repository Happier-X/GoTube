// Adapted from MyDouyin ce63a428cf4f tvbox/probe.go and app/tv_ui.go
// (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Use the same scoped transport and plugin grants as the catalog. Calling
// Home directly also avoids changing the last opened site during a probe.
func (p vodProfile) probeSite(ctx context.Context, site tvbox.Site) tvbox.SiteProbe {
	result := tvbox.SiteProbe{SiteKey: site.Key, SiteName: site.Name}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	started := time.Now()
	reader, err := p.reader(ctx, &vodPage{site: site})
	if err == nil {
		home, e := reader.Home(ctx, site)
		err = e
		if err == nil {
			result.CategoryCount = len(home.Categories)
		}
	}
	result.LatencyMs = int(time.Since(started).Milliseconds())
	switch {
	case errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded):
		result.Failure = tvbox.ProbeTimeout
	case ctx.Err() != nil:
		result.Failure = tvbox.ProbeNotRun
	case errors.Is(err, errVODPlugin) || errors.Is(err, errVODChanged):
		result.Err = "未授权"
	case err != nil:
		result.Err = "失败"
	default:
		result.OK = true
	}
	return result
}

func (p vodProfile) probeSites(ctx context.Context, sites []tvbox.Site, done func(int, tvbox.SiteProbe)) {
	type reply struct {
		index  int
		result tvbox.SiteProbe
	}
	replies := make(chan reply, 6)
	next, running := 0, 0
	for next < len(sites) || running > 0 {
		for next < len(sites) && running < cap(replies) && ctx.Err() == nil {
			i := next
			next++
			running++
			go func() { replies <- reply{i, p.probeSite(ctx, sites[i])} }()
		}
		select {
		case <-ctx.Done():
			return
		case r := <-replies:
			running--
			if ctx.Err() == nil {
				done(r.index, r.result)
			}
		}
	}
}
func probeLabel(p tvbox.SiteProbe) string {
	switch {
	case p.OK:
		return fmt.Sprintf("%d ms", p.LatencyMs)
	case p.Failure == tvbox.ProbeTimeout:
		return "超时"
	case p.Failure == tvbox.ProbeNotRun:
		return "未测"
	default:
		return firstNonempty(p.Err, "失败")
	}
}

func (m *vodManager) siteList(sites []tvbox.Site, active string, load func(vodPage)) {
	if len(sites) == 0 {
		return
	}
	if m.selection != nil {
		m.vodConfigCenter(m.selection.Peek(), "", nil)
	}
	view := ui.Current()
	t := m.task
	var cancel context.CancelFunc
	running := ui.NewSignal(false)
	count := ui.NewSignal(0)
	labels := make([]*ui.Signal[string], len(sites))
	indices := make([]int, len(sites))
	for i := range indices {
		indices[i] = i
		labels[i] = ui.NewSignal("")
	}
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Button(func() string {
			if running.Get() {
				return "停止测速"
			}
			return "一键测速"
		}).Style(touchStyle).Disabled(t.busy).OnClick(func() {
			if running.Peek() {
				cancel()
				running.Set(false)
				return
			}
			ctx, stop := context.WithCancel(t.ctx)
			cancel = stop
			for _, label := range labels {
				label.Set("")
			}
			count.Set(0)
			running.Set(true)
			go func() {
				m.profile.probeSites(ctx, sites, func(i int, r tvbox.SiteProbe) {
					view.Post(func() {
						if ctx.Err() != nil {
							return
						}
						labels[i].Set(probeLabel(r))
						count.Set(count.Peek() + 1)
					})
				})
				view.Post(func() {
					if ctx.Err() == nil {
						running.Set(false)
					}
					stop()
				})
			}()
		})
		ui.Show(func() bool { return running.Get() || count.Get() > 0 }, func() { ui.Textf("已测 %d/%d", count, len(sites)).Style(mutedStyle) })
	})
	vodRows(indices, func(i int) {
		site := sites[i]
		label := site.Name + " · " + vodSiteLabel(site)
		if active == site.Key {
			label = "上次使用 · " + label
		}
		ui.Row().Style(rowStyle).Children(func() {
			ui.Button(label).Style(touchStyle, equalCellStyle).Disabled(t.busy).OnClick(func() { load(vodPage{site: site, page: 1}) })
			ui.Text(func() string {
				if v := labels[i].Get(); v != "" {
					return v
				}
				if running.Get() {
					return "测速中"
				}
				return ""
			}).Style(mutedStyle)
		})
	})
}
