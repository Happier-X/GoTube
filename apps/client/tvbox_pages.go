package main

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only an opaque page number enters navigation. Source configs, plugin IDs,
// search text and playback URLs stay within the signed-in session.
type vodPageEntry struct {
	key, query     string
	hit            vodHit
	alternatives   []vodHit
	saved          tvbox.FavoriteEntry
	resume, follow bool
	cursor         vodCursor
	at             time.Duration
}
type vodNavigation struct {
	next    uint64
	entries []*vodPageEntry
}

func (n *vodNavigation) push(e vodPageEntry) string {
	n.next++
	e.key = fmt.Sprint(n.next)
	if len(n.entries) == 16 {
		n.entries = n.entries[1:]
	}
	n.entries = append(n.entries, &e)
	return e.key
}
func (n *vodNavigation) find(key string) *vodPageEntry {
	for _, e := range n.entries {
		if e.key == key {
			return e
		}
	}
	return nil
}
func (a *app) openLocalSearch(word string) {
	a.router.Push("/search?local=" + a.vodNav.push(vodPageEntry{query: word}))
}
func (a *app) openLocalFilm(h vodHit, hits []vodHit) {
	a.router.Push("/detail/local/" + a.vodNav.push(vodPageEntry{hit: h, alternatives: hits}) + "/vod")
}
func (a *app) openLocalRecord(ref tvbox.FavoriteEntry, resume, follow bool) {
	key := a.vodNav.push(vodPageEntry{saved: ref, resume: resume, follow: follow})
	if resume {
		a.router.Push("/play/local/" + key + "/vod/start")
		return
	}
	a.router.Push("/detail/local/" + key + "/vod")
}
func (a *app) playLocal(c vodCursor, at time.Duration) {
	a.router.Push("/play/local/" + a.vodNav.push(vodPageEntry{cursor: c, at: at}) + "/vod/start")
}

func (h vodHit) available(st tvbox.State) bool {
	if h.source.sel == nil {
		return false
	}
	want := h.source.sel.sub
	return slices.ContainsFunc(st.Subscriptions, func(sub tvbox.Subscription) bool {
		return sub.ID == want.ID && sub.URL == want.URL && sub.UserAgent == want.UserAgent
	})
}
func activeVODHits(st tvbox.State, hits []vodHit) []vodHit {
	return slices.DeleteFunc(slices.Clone(hits), func(h vodHit) bool { return !h.available(st) })
}
func (a *app) localFilmPage(e *vodPageEntry) {
	if e == nil {
		a.backButton()
		ui.Text("本机片源已过期，请返回重新选择").Style(mutedStyle)
		return
	}
	m := a.newVODManager(true)
	if m == nil {
		return
	}
	layout := a.playPageStyle()
	if runtime.GOOS == "android" && (e.cursor.film != nil || e.resume) {
		layout = s.Of(s.Padding(0), s.Gap(0))
		ui.OnCleanup(func() {
			if a.exitFullscreen != nil {
				a.exitFullscreen()
			}
		})
	}
	ui.Column().Style(pageStyle, layout).Children(func() {
		ui.Show(func() bool { return !a.fullscreen.Get() }, a.backButton)
		ui.Dynamic(func() {
			if m.state.Get() == nil {
				m.task.feedback()
				return
			}
			m.filmPage(e)
		})
	})
}

func sourceTabs(selected *ui.Signal[string], options ...string) {
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, option := range options {
			ui.Button(option).Style(touchStyle, s.When(func() bool { return selected.Get() == option }, s.TextColor(s.Palette.Accent))).OnClick(func() {
				if selected.Peek() != option {
					selected.Set(option)
				}
			})
		}
	})
}

const localVOD = "本机订阅"
const siteVOD = "站点"

// These are tabs in the existing library. Cloud operations never receive a
// local identifier and a cloud error cannot hide a local record.
func (a *app) localLibrary(kind string) {
	m := a.newVODManager(false)
	if m == nil {
		return
	}
	m.checkOnOpen = kind == vodFollowing
	filter := ui.NewSignal("")
	if kind != vodFollowing {
		ui.TextInput(filter).Placeholder("搜索片名或来源").Label("筛选"+kind).Style(s.Width(s.Fill), s.MinHeight(44))
	}
	ui.ScrollView().Style(scrollBodyStyle).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			m.feedback()
			ui.Dynamic(func() {
				if m.state.Get() == nil {
					return
				}
				m.watchRows(kind, filter, func(ref tvbox.FavoriteEntry, start bool) { a.openLocalRecord(ref, start, kind == vodFollowing) })
			})
		})
	})
}
func (a *app) localDownloads() {
	m := a.newVODManager(true)
	if m == nil {
		return
	}
	ui.Show(func() bool { return m.state.Get() != nil }, m.downloads, m.task.feedback)
}

func (a *app) localHome() {
	if a.username == nil || a.store == nil || a.api == nil {
		return
	}
	dir := vodProfileDir(a.store, a.api.base, a.username.Peek())
	if dir == "" {
		return
	}
	store := a.store
	ui.Show(func() bool { return a.router.Path() == "/" }, func() {
		rows := ui.NewSignalFunc([]tvbox.HistoryEntry(nil), nil)
		updates := ui.NewSignal(0)
		a.load(func(ctx context.Context, _ *apiClient) func() {
			var recent []tvbox.HistoryEntry
			if !store.loadSettings().HideContinueWatching {
				recent = a.vodWatch.open(dir).History()
			}
			count := 0
			if list, err := (vodProfile{dir: dir}).follows(ctx, nil); err == nil {
				for _, row := range *list {
					if row.New > 0 {
						count++
					}
				}
			}
			return func() { rows.Set(recent); updates.Set(count) }
		})
		ui.Dynamic(func() {
			list, n := rows.Get(), updates.Get()
			if len(list) == 0 && n == 0 {
				return
			}
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 8), s.Gap(8)).Children(func() {
				if n > 0 {
					ui.Button(fmt.Sprintf("我的追剧 · %d 部更新", n)).Style(touchStyle).OnClick(func() { a.router.Push("/favorites?local=follow") })
				}
				if len(list) == 0 {
					return
				}
				a.homeHeading("继续观看 · 本机订阅", "/history?local=1")
				homeShelf("本机续播", 190, list[:min(10, len(list))], func(h tvbox.HistoryEntry) {
					ui.ButtonBase().Label("继续观看 · " + h.Title).Style(sectionStyle).OnClick(func() { a.openLocalRecord(vodBookmark(h), true, false) }).Children(func() {
						ui.Text(h.Title).Style(s.SingleLine(true), s.FontWeight(s.Bold))
						ui.Text(watchProgress(h)).Style(mutedStyle, s.SingleLine(true))
						localProgress(h)
					})
				})
			})
		})
	})
}
func localProgress(h tvbox.HistoryEntry) {
	if h.Duration > 0 {
		ui.ProgressBar(max(0, min(1, float64(h.Position)/float64(h.Duration)))).Style(s.Width(s.Fill), s.Height(4))
	}
}

func (a *app) vodSettings() {
	menuAction("点播订阅与批量导入", func() { a.router.Push("/tvbox-browse?local=1") })
	menuAction("网盘登录与分享播放", func() { a.router.Push("/drive-companion") })
	menuAction("OpenList / WebDAV 媒体库", func() { a.router.Push("/tvbox-library") })
	if runtime.GOOS != "android" {
		menuAction("本机下载", func() { a.router.Push("/phone-downloads") })
	}
	live := func() { menuAction("直播订阅", func() { a.router.Push("/live?local=1") }) }
	if runtime.GOOS == "android" {
		ui.Show(func() bool { return a.mobileConfig.Get().CanWatchLive }, live)
	} else {
		live()
	}
	m := a.newVODManager(false)
	if m == nil {
		return
	}
	m.feedback()
	ui.Show(func() bool { return m.state.Get() != nil }, func() { m.commentSource(); m.backupPanel() })
}
func localMatches(q string, ref tvbox.FavoriteEntry) bool {
	return strings.Contains(strings.ToLower(ref.Title+" "+ref.SiteName), strings.ToLower(strings.TrimSpace(q)))
}

func (a *app) sourceBrowser(local bool) {
	initial := siteVOD
	if local {
		initial = localVOD
	}
	selected := ui.NewSignal(initial)
	sourceTabs(selected, siteVOD, localVOD)
	ui.Show(func() bool { return selected.Get() == siteVOD }, a.boxBrowse, func() {
		m := a.newVODManager(false)
		if m == nil {
			return
		}
		if runtime.GOOS == "android" {
			vodScroll(m.browsePanel)
		} else {
			m.browsePanel()
		}
	})
}
func (a *app) liveTabs(r *ui.Route) {
	ui.Dynamic(func() {
		if runtime.GOOS == "android" && !a.mobileConfig.Get().CanWatchLive {
			a.livePage("")
			return
		}
		initial := siteVOD
		if r.Query("local") != "" {
			initial = localVOD
		}
		selected := ui.NewSignal(initial)
		ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
			ui.Show(func() bool { return !a.fullscreen.Get() }, func() { sourceTabs(selected, siteVOD, localVOD) })
			ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
				ui.Show(func() bool { return selected.Get() == siteVOD }, func() { a.livePage("") }, func() { ui.Show(r.Active, func() { a.libraryBrowser(true) }) })
			})
		})
	})
}
func (a *app) downloadTabs(local bool) {
	initial := "本机视频"
	if local || runtime.GOOS != "android" {
		initial = localVOD
	}
	selected := ui.NewSignal(initial)
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
			a.backButton()
			if runtime.GOOS == "android" {
				sourceTabs(selected, "本机视频", localVOD)
			}
		})
		ui.Show(func() bool { return selected.Get() == localVOD }, a.localDownloads, func() {
			ui.Box().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() { a.phoneDownloads("") })
		})
	})
}
func (a *app) libraryTabs(favorite bool, r *ui.Route) {
	ui.Dynamic(func() {
		kind := vodHistory
		options := []string{siteVOD, localVOD}
		if favorite {
			kind = vodFavorites
			options = append(options, vodFollowing)
		}
		initial := siteVOD
		if opt := r.Query("local"); opt != "" {
			initial = localVOD
			if opt == "follow" && favorite {
				initial = vodFollowing
			}
		}
		selected := ui.NewSignal(initial)
		ui.Column().Style(pageStyle).Children(func() {
			a.backButton()
			a.contentTitle(kind)
			sourceTabs(selected, options...)
			ui.Dynamic(func() {
				switch selected.Get() {
				case siteVOD:
					a.libraryContent(favorite, false)
				case localVOD:
					ui.Show(r.Active, func() { a.localLibrary(kind) })
				case vodFollowing:
					ui.Show(r.Active, func() { a.localLibrary(vodFollowing) })
				}
			})
		})
	})
}
func (a *app) localSourceAction(d *searchResult) {
	if d == nil || d.Title == "" || d.live || d.short || d.Source == "directplay" || a.api == nil || a.api.scope.special(d.Source) {
		return
	}
	ui.Button("在本机订阅中查找").Style(touchStyle).OnClick(func() { a.openLocalSearch(d.Title) })
}

func (a *app) subscriptionSearch(query *ui.Signal[string], auto bool) {
	dir := vodProfileDir(a.store, a.api.base, a.username.Peek())
	if dir == "" {
		ui.Text("本机存储不可用").Style(dangerStyle)
		return
	}
	t := a.task()
	m := &vodManager{task: t, profile: vodProfile{dir: dir, http: newCMSHTTP(), api: a.api}}
	ui.OnCleanup(m.profile.http.CloseIdleConnections)
	submitted := ui.NewSignal("")
	results := ui.NewSignalFunc([]searchResult(nil), nil)
	searched := ui.NewSignal(false)
	var reply *vodSearchResult
	clear := func() { submitted.Set(""); results.Set(nil); searched.Set(false); t.status.Set(""); reply = nil }
	submit := func() {
		if t.busy.Peek() || t.ctx.Err() != nil {
			return
		}
		word := normalizeSearchQuery(query.Peek())
		if word == "" {
			t.status.Set("请输入片名")
			return
		}
		clear()
		submitted.Set(word)
		m.run(20*time.Second, func(ctx context.Context) (func(), error) {
			st := tvbox.NewStore(m.profile.dir).LoadState()
			res, err := m.profile.search(ctx, st, word)
			if err != nil {
				return nil, err
			}
			var items []searchResult
			for _, g := range res.groups {
				items = append(items, g.items...)
			}
			return func() { reply = res; results.Set(items); searched.Set(true); t.status.Set(res.summary()) }, nil
		})
	}
	if auto && query.Peek() != "" {
		ui.Current().Post(submit)
	}
	if a.mobileConfig != nil {
		searchField(query, t.busy, submit, func() {}, clear)
	} else {
		ui.Row().Style(rowStyle).Children(func() {
			ui.TextInput(query).Autocorrect(false).OnSubmit(submit).Label("搜索").Placeholder("搜索电影、电视剧…").Style(equalCellStyle, s.MinHeight(48))
			ui.Show(func() bool { return query.Get() != "" }, func() {
				ui.Button("清除").Style(touchStyle).Disabled(t.busy).OnClick(func() { query.Set(""); clear() })
			})
			ui.PrimaryButton("搜索").Style(touchStyle).Disabled(t.busy).OnClick(submit)
		})
	}
	ui.ScrollView().Style(scrollBodyStyle).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			ui.Show(func() bool { return submitted.Get() == "" }, func() {
				ui.Text("搜索本机点播订阅，仅调用已授权的插件。关键词不会写入站点搜索历史。").Style(mutedStyle)
				ui.Button("管理点播订阅").Style(touchStyle).OnClick(func() { a.router.Push("/tvbox-browse?local=1") })
			})
			ui.Show(func() bool { return t.status.Get() != "" }, func() { ui.Text(t.status).Style(mutedStyle) })
			ui.Show(t.busy, func() {
				ui.Button("取消操作").Style(touchStyle).OnClick(func() {
					if m.cancel != nil {
						m.cancel()
					}
				})
			})
			a.resultPanel(submitted, results, t.busy, searched, func() { query.Set(submitted.Peek()); submit() }, func(groups []searchGroup) {
				if reply != nil {
					m.resultCards(groups, reply, a.openLocalFilm)
				}
			})
		})
	})
}

func (m *vodManager) resultCards(groups []searchGroup, r *vodSearchResult, open func(vodHit, []vodHit)) {
	chosen := ui.NewSignal[*searchGroup](nil)
	ui.Dynamic(func() {
		if group := chosen.Get(); group != nil {
			ui.Button("返回搜索结果").Style(touchStyle).OnClick(func() { chosen.Set(nil) })
			ui.Text(group.items[0].Title).Style(titleStyle)
			hits := r.hits(*group)
			vodRows(hits, func(h vodHit) {
				ui.Button(strings.TrimSpace(h.item.SourceName + "  " + h.item.Year)).Style(touchStyle).OnClick(func() { open(h, hits) })
			})
			return
		}
		localGrid(groups, func(group searchGroup) {
			item := group.items[0]
			label := item.SourceName
			if len(group.items) > 1 {
				label = fmt.Sprintf("%d 个片源", len(group.items))
			}
			m.localCard(item.Title, strings.Join(compactPlaybackMeta(item.Year, label), " · "), item.Poster, func() {
				if len(group.items) > 1 {
					chosen.Set(&group)
					return
				}
				h := r.hits(group)[0]
				open(h, nil)
			})
		})
	})
}
func localGrid[T any](items []T, render func(T)) {
	limit := ui.NewSignal(30)
	ui.Dynamic(func() {
		n := min(limit.Get(), len(items))
		mediaGrid(items[:n], render)
		if n < len(items) {
			ui.Button("显示更多").Style(touchStyle).OnClick(func() { limit.Set(limit.Peek() + 30) })
		}
	})
}
func (m *vodManager) localCard(title, meta, poster string, open func()) {
	mediaPosterContent(title, meta, "", 2.0/3, open, func() {
		if m == nil || !allowedVOD(poster) {
			ui.Text(truncateRunes(title, 12)).Style(s.Padding(10), mutedStyle)
			return
		}
		m.artwork(poster, false, true)
	})
}
