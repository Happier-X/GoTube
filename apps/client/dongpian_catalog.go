package main

import (
	"bytes"
	"context"
	"image"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type dpBrowsePage struct {
	client           *dpClient
	keyword, channel string
	cursors          []string
	items            []tvbox.Vod
	next             string
}

// The plugin uses opaque cursors. Keep the trail, without retaining the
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
	saved := ui.NewSignal(false)
	load := func(p dpBrowsePage) {
		if len(p.cursors) == 0 {
			p.cursors = []string{""}
		}
		m.run(30*time.Second, func(ctx context.Context) (func(), error) {
			items, next, err := p.client.browse(ctx, p.keyword, p.channel, p.cursors[len(p.cursors)-1])
			if err != nil {
				return nil, err
			}
			p.items, p.next = items, next
			return func() {
				if ctx.Err() != nil {
					return
				}
				page.Set(&p)
				query.Set(p.keyword)
			}, nil
		})
	}
	connect := func(key string, remember bool) {
		m.run(30*time.Second, func(ctx context.Context) (func(), error) {
			stored := key == ""
			if stored {
				var err error
				key, err = m.profile.dpKey(ctx)
				if err != nil || key == "" {
					return func() {
						saved.Set(err != nil)
						if err != nil {
							t.status.Set(err.Error())
						}
					}, nil
				}
			}
			client := newDPClient(key)
			items, next, err := client.browse(ctx, "", "home", "")
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			var saveErr error
			if err == nil && remember && !stored {
				saveErr = m.profile.saveDPKey(ctx, key)
			}
			return func() {
				if ctx.Err() != nil {
					return
				}
				if stored {
					saved.Set(true)
				}
				if err != nil {
					t.status.Set(err.Error())
					return
				}
				if saveErr != nil {
					t.status.Set("授权成功，但未能安全保存新密钥。本次可用。")
				} else if remember {
					saved.Set(true)
				}
				page.Set(&dpBrowsePage{client: client, channel: "home", cursors: []string{""}, items: items, next: next})
			}, nil
		})
	}
	ui.Current().Post(func() {
		if t.ctx.Err() == nil && page.Peek() == nil && !t.busy.Peek() {
			connect("", false)
		}
	})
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
					ui.Button("授权设置").Style(touchStyle).Disabled(t.busy).OnClick(func() {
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
					vodScroll(func() { m.dpConnect(saved, connect) })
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

// Hand off only the fixed public homepage, never API credentials or playback tokens.
func dpWebsite() {
	view := ui.Current()
	failed := ui.NewSignal(false)
	message := ui.NewSignal("")
	ui.Text("网页观看").Style(titleStyle)
	ui.Text("无需填写 API 密钥。在浏览器中搜索和播放，登录状态与播放记录由官网管理。").Style(mutedStyle)
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Button("打开懂片帝官网").Style(touchStyle).OnClick(func() {
			view.OpenURLThen(dpOrigin, func(err error) {
				failed.Set(err != nil)
				message.Set("")
			})
		})
		ui.Show(failed, func() {
			ui.Button("复制官网地址").Style(touchStyle).OnClick(func() {
				view.WriteClipboardThen(dpOrigin, func(err error) {
					if err != nil {
						message.Set("复制失败，请手动输入网址")
						return
					}
					message.Set("已复制官网地址")
				})
			})
		})
	})
	ui.Show(failed, func() {
		ui.Text("无法打开浏览器，请访问 " + dpOrigin).Style(mutedStyle)
		ui.Show(func() bool { return message.Get() != "" }, func() { ui.Text(message).Style(mutedStyle) })
	})
}

func (m *vodManager) dpConnect(saved *ui.Signal[bool], load func(string, bool)) {
	t := m.task
	key := ui.NewSignal("")
	remember := ui.NewSignal(true)
	connect := func() {
		if t.busy.Peek() {
			return
		}
		value := strings.TrimSpace(key.Peek())
		if value == "" || len(value) > 4096 {
			t.status.Set("请填写有效的懂片帝 API 密钥")
			return
		}
		key.Set("")
		load(value, remember.Peek())
	}
	dpWebsite()
	ui.Text("GoTube 内播放").Style(titleStyle)
	ui.Text("请使用服务方授权的懂片帝 API 密钥。仅向 www.dongpian.ai 发送请求签名。").Style(mutedStyle)
	ui.Show(saved, func() {
		ui.Text("本机已有授权记录。仅本次使用新密钥时，原记录不变。").Style(mutedStyle)
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Button("用已保存的密钥重试").Style(touchStyle).Disabled(t.busy).OnClick(func() { load("", false) })
			ui.Button("清除本机密钥").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				m.run(5*time.Second, func(context.Context) (func(), error) {
					return func() {
						saved.Set(false)
						key.Set("")
						t.status.Set("已清除本机密钥")
					}, m.profile.forgetDPKey()
				})
			})
		})
	})
	ui.TextInput(key).Password(true).Autocorrect(false).ReadOnly(t.busy).OnSubmit(connect).Label("API 密钥").Style(s.Width(s.Fill), s.MinHeight(46))
	ui.Checkbox(remember, "验证成功后在本机加密保存").Disabled(t.busy)
	ui.Button("验证并加载推荐").Style(primaryStyle).Disabled(t.busy).OnClick(connect)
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
