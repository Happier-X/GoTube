package main

import (
	"bytes"
	"context"
	"image"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/atomicfile"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only the validated origin belongs in this account's local profile. The
// password and the Web session stay with the client until the page closes.
func (p vodProfile) dpOrigin() string {
	if p.dir == "" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(p.dir, "dongpian-origin"))
	if err != nil {
		return ""
	}
	c, err := newDPClient(string(raw), "")
	if err != nil {
		return ""
	}
	return c.origin
}

func (p vodProfile) rememberDP(c *dpClient) error {
	if p.dir == "" {
		return errVODWrite
	}
	return atomicfile.Write(filepath.Join(p.dir, "dongpian-origin"), []byte(c.origin), 0600)
}

type dpBrowsePage struct {
	client           *dpClient
	keyword, channel string
	cursors          []string
	items            []tvbox.Vod
	next             string
}

// The gateway uses opaque cursors. Keep the trail, without retaining the
// previous pages' artwork or copying a newly edited search into pagination.
func (p dpBrowsePage) move(forward bool) (dpBrowsePage, bool) {
	if forward {
		if p.next == "" || slices.Contains(p.cursors, p.next) {
			return p, false
		}
		p.cursors = append(slices.Clip(p.cursors), p.next)
	} else {
		if len(p.cursors) < 2 {
			return p, false
		}
		p.cursors = p.cursors[:len(p.cursors)-1]
	}
	p.items, p.next = nil, ""
	return p, true
}

func (m *vodManager) dpCatalog(back func()) {
	t := m.task
	page := ui.NewSignal[*dpBrowsePage](nil)
	detail := ui.NewSignal[*tvbox.VodDetail](nil)
	query := ui.NewSignal("")
	load := func(p dpBrowsePage) {
		connecting := page.Peek() == nil
		if len(p.cursors) == 0 {
			p.cursors = []string{""}
		}
		m.run(30*time.Second, func(ctx context.Context) (func(), error) {
			items, next, err := p.client.browse(ctx, p.keyword, p.channel, p.cursors[len(p.cursors)-1])
			if err != nil {
				return nil, err
			}
			p.items, p.next = items, next
			failedSave := connecting && ctx.Err() == nil && m.profile.rememberDP(p.client) != nil
			return func() {
				if ctx.Err() != nil {
					return
				}
				page.Set(&p)
				query.Set(p.keyword)
				if failedSave {
					t.status.Set("已连接，服务地址未能保存到本机")
				}
			}, nil
		})
	}
	ui.Show(func() bool { return detail.Get() != nil }, func() {
		m.dpPlayer(page.Peek().client, detail.Peek(), func() {
			t.status.Set("")
			detail.Set(nil)
		})
	}, func() {
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(8)).Children(func() {
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.Button("返回").Style(touchStyle).OnClick(back)
				ui.Text("懂片帝").Style(titleStyle)
				ui.Show(func() bool { return page.Get() != nil }, func() {
					ui.Button("断开连接").Style(touchStyle).Disabled(t.busy).OnClick(func() {
						page.Set(nil)
						query.Set("")
						t.status.Set("")
					})
				})
			})
			m.feedback()
			ui.Dynamic(func() {
				p := page.Get()
				if p == nil {
					vodScroll(func() { m.dpConnect(load) })
					return
				}
				vodScroll(func() {
					m.dpResults(*p, query, load, func(item tvbox.Vod) {
						m.run(30*time.Second, func(ctx context.Context) (func(), error) {
							d, err := p.client.detail(ctx, item.ID)
							return func() {
								if ctx.Err() == nil {
									detail.Set(d)
								}
							}, err
						})
					})
				})
			})
		})
	})
}

func (m *vodManager) dpConnect(load func(dpBrowsePage)) {
	t := m.task
	address, password := ui.NewSignal(m.profile.dpOrigin()), ui.NewSignal("")
	ui.Watch(address.Get, func(_, _ string) { password.Set("") })
	connect := func() {
		if t.busy.Peek() {
			return
		}
		c, err := newDPClient(strings.TrimSpace(address.Peek()), password.Peek())
		if err != nil {
			t.status.Set(err.Error())
			return
		}
		load(dpBrowsePage{client: c, channel: "home"})
	}
	ui.Text("连接已启用懂片帝插件的 MyDouyin Web 服务。请使用你信任的公网 HTTPS 地址。").Style(mutedStyle)
	ui.TextInput(address).Autocorrect(false).ReadOnly(t.busy).Placeholder("https://example.org").Label("MyDouyin Web 地址").Style(s.Width(s.Fill), s.MinHeight(46))
	ui.TextInput(password).Password(true).Autocorrect(false).ReadOnly(t.busy).OnSubmit(connect).Placeholder("访问口令（选填）").Label("访问口令（选填）").Style(s.Width(s.Fill), s.MinHeight(46))
	ui.Text("本机仅记住服务地址，访问口令仅本次使用。").Style(mutedStyle)
	ui.Button("连接并浏览").Style(primaryStyle).Disabled(t.busy).OnClick(connect)
}

func (m *vodManager) dpResults(p dpBrowsePage, query *ui.Signal[string], load func(dpBrowsePage), open func(tvbox.Vod)) {
	busy := m.task.busy
	search := func() {
		if q := strings.TrimSpace(query.Peek()); q != "" && !busy.Peek() {
			load(dpBrowsePage{client: p.client, keyword: q, channel: "home"})
		}
	}
	ui.Row().Style(rowStyle).Children(func() {
		ui.TextInput(query).ReadOnly(busy).OnSubmit(search).Placeholder("输入片名").Label("搜索懂片帝").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(44))
		ui.Button("搜索").Style(primaryStyle).Disabled(busy).OnClick(search)
	})
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, ch := range []struct{ key, title string }{
			{"home", "推荐"}, {"short", "短剧"}, {"movie", "电影"}, {"series", "剧集"}, {"anime", "动漫"}, {"variety", "综艺"}, {"calendar", "追剧表"},
		} {
			active := p.keyword == "" && p.channel == ch.key
			ui.Button(ch.title).Style(touchStyle, s.When(active, s.TextColor(s.Palette.Accent))).Disabled(busy).OnClick(func() {
				load(dpBrowsePage{client: p.client, channel: ch.key})
			})
		}
	})
	if p.keyword != "" {
		ui.Text("搜索 · " + p.keyword).Style(titleStyle)
	}
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		if prev, ok := p.move(false); ok {
			ui.Button("上一页").Style(touchStyle).Disabled(busy).OnClick(func() { load(prev) })
		}
		if next, ok := p.move(true); ok {
			ui.Button("下一页").Style(touchStyle).Disabled(busy).OnClick(func() { load(next) })
		}
	})
	if len(p.items) == 0 {
		ui.Text("暂无影片，可切换分类或搜索").Style(mutedStyle)
	}
	localGrid(p.items, func(item tvbox.Vod) {
		meta := strings.Join(compactPlaybackMeta(item.Year, item.Remarks), " · ")
		mediaPosterContent(item.Title, meta, "", 2.0/3, func() {
			if !busy.Peek() {
				open(item)
			}
		}, func() { m.dpPoster(p.client, item) })
	})
}

func (m *vodManager) dpPoster(c *dpClient, item tvbox.Vod) {
	src := ui.NewSignal[ui.ImageSource](nil)
	ui.Dynamic(func() {
		if img := src.Get(); img != nil {
			ui.Image(func() ui.ImageSource { return img }).Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(8))
		} else {
			ui.Text(truncateRunes(item.Title, 12)).Style(s.Padding(10), mutedStyle)
		}
	})
	if item.CoverURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(m.task.ctx, 8*time.Second)
	ui.OnCleanup(cancel)
	m.task.a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
		b, err := c.cover(ctx, item.CoverURL)
		if err != nil || len(b) > 5<<20 {
			return func() {}
		}
		size, _, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || size.Width <= 0 || size.Height <= 0 || size.Width > 8192 || size.Height > 8192 || size.Width*size.Height > 12_000_000 {
			return func() {}
		}
		img, err := ui.DecodeBitmapScaled(b, 360)
		return func() {
			if err == nil && ctx.Err() == nil {
				src.Set(img)
			}
		}
	})
}
