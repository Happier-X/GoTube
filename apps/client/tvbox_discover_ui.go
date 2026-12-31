// Adapted from MyDouyin ce63a428cf4f app/tv_ui.go (Apache-2.0).
// See internal/mytv/NOTICE.
package main

import (
	"context"
	"path/filepath"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func hasDiscoverSources(dir string) bool {
	return len(tvbox.NewStore(dir).LoadState().Subscriptions) > 0 || len(tvbox.NewStore(filepath.Join(dir, "search")).LoadState().Libraries) > 0
}

func (m *vodManager) resumePick(st *tvbox.State) bool {
	if m.pendingPick == nil || m.pendingPick.query == "" || len(st.Subscriptions) == 0 {
		return false
	}
	word := m.pendingPick.query
	m.pendingPick.query = ""
	m.task.a.openLocalSearch(word)
	return true
}

func (n *vodNavigation) revision() *ui.Signal[int] {
	if n.discoveryRevision == nil {
		n.discoveryRevision = ui.NewSignal(0)
	}
	return n.discoveryRevision
}

func (m *vodManager) discoverSettings() {
	open := ui.NewSignal(false)
	ui.Button("本机选片与 TMDB 设置").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() { m.discoverPreferences(mygo.Secrets) })
}

func (m *vodManager) discoverPreferences(secrets discoverSecrets) {
	t := m.task.a.task()
	p := m.profile
	rev := t.a.vodNav.revision()
	draft := ui.NewSignal("")
	saved := ui.NewSignal(discoverConfig{})
	view := ui.Current()
	run := func(work func(context.Context) (discoverConfig, string, bool)) {
		if t.ctx.Err() != nil || t.busy.Peek() {
			return
		}
		t.status.Set("")
		t.busy.Set(true)
		go func() {
			ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
			defer cancel()
			cfg, msg, written := work(ctx)
			view.Post(func() {
				if t.a.api != p.api {
					return
				}
				if written {
					rev.Set(rev.Peek() + 1)
				}
				if t.ctx.Err() != nil {
					return
				}
				saved.Set(cfg)
				t.busy.Set(false)
				t.status.Set(msg)
				if written {
					draft.Set("")
				}
			})
		}()
	}
	view.Post(func() {
		run(func(context.Context) (discoverConfig, string, bool) {
			cfg, err := loadDiscoverConfig(secrets, p.dir)
			if err != nil {
				return discoverConfig{}, "无法读取系统凭据库，暂用豆瓣", false
			}
			return cfg, "", false
		})
	})
	apply := func(next discoverConfig, test, write bool) {
		old := saved.Peek()
		run(func(ctx context.Context) (discoverConfig, string, bool) {
			if test {
				if next.key == "" {
					return old, "请先填写 TMDB 密钥", false
				}
				kind, err := testDiscoverKey(ctx, p.http, next.key)
				if err != nil {
					return old, err.Error(), false
				}
				if !write {
					return old, kind + " 验证通过", false
				}
			}
			if ctx.Err() != nil || next.save(secrets, p.dir) != nil {
				return old, "未能更新系统凭据库，原设置保留", false
			}
			if next.key == "" {
				return next, "密钥已清除，已使用豆瓣", true
			}
			return next, "已切换到" + next.source(), true
		})
	}
	ui.Text(func() string { return "当前片单来源 · " + saved.Get().source() }).Style(titleStyle)
	ui.Text("默认使用豆瓣。TMDB 密钥按站点和账号保存在本机系统凭据库，仅用于选片，不随订阅导出。TMDB 请求失败时自动使用豆瓣。").Style(mutedStyle)
	ui.TextInput(draft).Password(true).Autocorrect(false).ReadOnly(t.busy).Label("TMDB 密钥").Placeholder("v3 API Key 或 v4 读取令牌").Style(s.Width(s.Fill), s.MinHeight(44))
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Button("测试密钥").Style(touchStyle).Disabled(t.busy).OnClick(func() {
			apply(discoverConfig{key: firstNonempty(strings.TrimSpace(draft.Peek()), saved.Peek().key)}, true, false)
		})
		ui.Button("保存并使用 TMDB").Style(touchStyle).Disabled(t.busy).OnClick(func() { apply(discoverConfig{key: strings.TrimSpace(draft.Peek())}, true, true) })
		ui.Show(func() bool { return saved.Get().key != "" }, func() {
			ui.Button(func() string {
				if saved.Get().douban {
					return "使用已存 TMDB 密钥"
				}
				return "切换到豆瓣"
			}).Style(touchStyle).Disabled(t.busy).OnClick(func() { cfg := saved.Peek(); cfg.douban = !cfg.douban; apply(cfg, false, true) })
			confirmedAdminAction(t, "清除密钥", "删除当前账号的本机 TMDB 密钥并使用豆瓣？", func() { apply(discoverConfig{}, false, true) })
		})
	})
	t.feedback()
}

func (a *app) discoverPanel(dir string, home bool, search func(string)) {
	expanded := ui.NewSignal(home)
	rev := a.vodNav.revision()
	ui.Row().Style(rowStyle).Children(func() {
		ui.Text("本机选片").Role(ui.RoleHeading).Level(2).Style(titleStyle, s.Grow(1))
		ui.Button(func() string {
			if expanded.Get() {
				return "收起片单"
			}
			return "热门与心情选片"
		}).Style(touchStyle).OnClick(func() { expanded.Set(!expanded.Peek()) })
	})
	ui.Show(expanded, func() {
		t := a.task()
		m := &vodManager{task: t, profile: vodProfile{dir: dir, http: vodHTTP(a.store.loadSettings().VODProxy, false), api: a.api}}
		ui.OnCleanup(m.profile.http.CloseIdleConnections)
		selected := ui.NewSignal(discoverQuery{category: "movie_hot"})
		m.discoverFilters(selected)
		ui.Dynamic(func() {
			rev.Get()
			q := selected.Get()
			m.discoverResults(q, home, mygo.Secrets, func(item tvbox.DiscoverItem, hasSources bool) {
				a.vodNav.rememberPick(item)
				if !hasSources {
					id := a.vodNav.push(vodPageEntry{query: item.Title})
					a.router.Push("/tvbox-browse?local=1&pick=" + id)
				} else if search != nil {
					search(item.Title)
				} else {
					a.openLocalSearch(item.Title)
				}
			})
		})
	})
}

func (m *vodManager) discoverFilters(selected *ui.Signal[discoverQuery]) {
	strip := func(body func()) { ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Overflow(s.ScrollX)).Children(body) }
	strip(func() {
		for _, cat := range tvbox.DiscoverCategories() {
			active := func() bool { return selected.Get() == (discoverQuery{category: cat.ID}) }
			ui.Button(cat.Name).Style(touchStyle, s.When(active, s.TextColor(s.Palette.Accent))).OnClick(func() { selected.Set(discoverQuery{category: cat.ID}) })
		}
	})
	ui.Row().Style(rowStyle).Children(func() {
		ui.Text("心情").Style(mutedStyle)
		ui.Column().Style(equalCellStyle).Children(func() {
			strip(func() {
				for _, preset := range tvbox.MoodPresets() {
					active := func() bool { return selected.Get().mood == preset.Label }
					ui.Button(preset.Label).Style(touchStyle, s.When(active, s.TextColor(s.Palette.Accent))).OnClick(func() {
						next := selected.Peek()
						if next.mood == preset.Label {
							next.mood = ""
						} else {
							next.mood = preset.Label
						}
						selected.Set(next)
					})
				}
			})
		})
	})
}

func (m *vodManager) discoverResults(q discoverQuery, home bool, secrets discoverSecrets, pick func(tvbox.DiscoverItem, bool)) {
	t, p := m.task, m.profile
	view := ui.Current()
	ctx, closeList := context.WithCancel(t.ctx)
	ui.OnCleanup(closeList)
	pages := ui.NewSignalFunc([]*discoverPage(nil), nil)
	busy, more := ui.NewSignal(false), ui.NewSignal(false)
	problem, source := ui.NewSignal(""), ui.NewSignal("")
	available := ui.NewSignal(false)
	seen := map[string]bool{}
	reader := discoveryReader(p.http)
	load := func() {
		if ctx.Err() != nil || busy.Peek() {
			return
		}
		busy.Set(true)
		problem.Set("")
		index := len(pages.Peek()) + 1
		go func() {
			work, cancel := context.WithTimeout(ctx, 16*time.Second)
			defer cancel()
			config, configErr := loadDiscoverConfig(secrets, p.dir)
			page, err := q.fetch(work, reader, index, config.activeKey())
			var hasSources bool
			if err == nil {
				if index == 1 {
					hasSources = hasDiscoverSources(p.dir)
					local := tvbox.NewStore(filepath.Join(p.dir, "search")).LoadState()
					page.prepare(t.a.vodWatch.open(p.dir), local.SearchHistory, seen)
				} else {
					page.prepare(nil, nil, seen)
				}
			}
			view.Post(func() {
				if ctx.Err() != nil || t.a.api != p.api {
					return
				}
				busy.Set(false)
				if err != nil {
					problem.Set("片单暂时不可用，请检查网络后重试")
					return
				}
				label := config.source()
				if configErr != nil {
					label = "无法读取系统密钥，已使用豆瓣"
				} else if page.fallback {
					label = "TMDB 暂不可用，已使用豆瓣"
				}
				source.Set(label)
				if index == 1 {
					available.Set(hasSources)
				}
				if len(page.items) > 0 {
					pages.Set(append(pages.Peek(), &page))
				} else if index == 1 {
					problem.Set("暂时没有匹配的影片")
				}
				more.Set(page.more)
			})
		}()
	}
	view.Post(load)
	ui.Show(func() bool { return source.Get() != "" }, func() {
		ui.Text(func() string { return source.Get() + " · 按本机观看、收藏和搜索记录推荐" }).Style(mutedStyle)
		ui.Show(func() bool { return !available.Get() }, func() { ui.Text("点影片可先添加片源，添加后自动搜索片名。").Style(mutedStyle) })
	})
	render := func(item tvbox.DiscoverItem) {
		meta := strings.Join(compactPlaybackMeta(item.Year, item.Score, item.Area), " · ")
		m.localCard(item.Title, meta, item.CoverURL, func() { pick(item, available.Peek()) })
	}
	ui.For(pages, func(page *discoverPage) int { return page.number }, func(page *discoverPage) {
		if home {
			homeShelf("本机推荐", 112, page.items, render)
		} else {
			localGrid(page.items, render)
		}
	})
	ui.Show(busy, func() { ui.Text("正在加载片单…").Style(mutedStyle) }, func() {
		ui.Show(func() bool { return problem.Get() != "" }, func() {
			ui.Row().Style(rowStyle).Children(func() {
				ui.Text(problem).Style(equalCellStyle, mutedStyle)
				ui.Button("重试").Style(touchStyle).OnClick(load)
			})
		}, func() { ui.Show(more, func() { ui.Button("加载更多影片").Style(touchStyle).OnClick(load) }) })
	})
}
