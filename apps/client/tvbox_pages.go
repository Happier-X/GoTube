package main

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only an opaque page number enters navigation. Source configs, plugin IDs,
// search text and playback URLs stay within the signed-in session.
type vodPageEntry struct {
	file           *vodFileHit
	key, query     string
	hit            vodHit
	alternatives   []vodHit
	saved          tvbox.FavoriteEntry
	resume, follow bool
	cursor         vodCursor
	at             time.Duration
}
type vodNavigation struct {
	hints             map[string]tvbox.DiscoverItem
	discoveryRevision *ui.Signal[int]
	next              uint64
	entries           []*vodPageEntry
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
	if pandaBuiltin(want) {
		return true
	}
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
	sourceTabsWithAction(selected, nil, options...)
}

func sourceTabsWithAction(selected *ui.Signal[string], extra func(), options ...string) {
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, option := range options {
			ui.Button(option).Style(touchStyle, s.When(func() bool { return selected.Get() == option }, s.TextColor(s.Palette.Accent))).OnClick(func() {
				if selected.Peek() != option {
					selected.Set(option)
				}
			})
		}
		if extra != nil {
			extra()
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
		hasSources := ui.NewSignal(false)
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
			available := hasDiscoverSources(dir)
			return func() { rows.Set(recent); updates.Set(count); hasSources.Set(available) }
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
		ui.Show(hasSources, func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12, 8), s.Gap(8)).Children(func() { a.discoverPanel(dir, true, nil) })
		})
	})
}
func localProgress(h tvbox.HistoryEntry) {
	if h.Duration > 0 {
		ui.ProgressBar(max(0, min(1, float64(h.Position)/float64(h.Duration)))).Style(s.Width(s.Fill), s.Height(4))
	}
}

func (a *app) vodSettings() {
	menuAction("PandaTV · 爱看官方与第三方片源", func() { a.openPanda("") })
	menuAction("懂片帝", func() { a.router.Push("/dongpian") })
	menuAction("点播订阅与批量导入", func() { a.router.Push("/tvbox-browse?local=1") })
	if runtime.GOOS == "android" {
		menuAction("饭太硬 Guard 兼容模式", func() {
			d := a.api.direct
			go func() {
				var changed bool
				if mygo.Native(moonAndroidPlugin).Call(context.Background(), "guardSettings", nil, &changed) == nil && changed && d != nil {
					d.mu.Lock()
					clear(d.nativeFailures)
					d.mu.Unlock()
				}
			}()
		})
	}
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
	ui.Show(func() bool { return m.state.Get() != nil }, func() {
		m.discoverSettings()
		m.commentSource()
		m.backupPanel()
		m.syncPanel()
		m.androidJSPanel()
		m.loungePanel()
	})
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
	sourceTabsWithAction(selected, func() {
		ui.Button("PandaTV").Style(touchStyle).OnClick(func() { a.openPanda("") })
		ui.Button("懂片帝").Style(touchStyle).OnClick(func() { a.router.Push("/dongpian") })
	}, siteVOD, localVOD)
	pending := a.vodNav.find(a.router.Query("pick"))
	ui.Show(func() bool { return selected.Get() == siteVOD }, a.boxBrowse, func() {
		m := a.newVODManager(false)
		if m == nil {
			return
		}
		if pending != nil {
			m.pendingPick = pending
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
	ui.Button("在 PandaTV 中查找").Style(touchStyle).OnClick(func() { a.openPanda(d.Title) })
	a.dpSourceAction(d.Title)
}

func (a *app) subscriptionSearch(query *ui.Signal[string], auto bool) {
	t := a.task()
	shelf := a.newSearchShelf(t)
	if shelf == nil {
		ui.Text("本机存储不可用").Style(dangerStyle)
		return
	}
	dir := vodProfileDir(a.store, a.api.base, a.username.Peek())
	m := &vodManager{task: t, profile: vodProfile{dir: dir, http: vodHTTP(a.store.loadSettings().VODProxy, false), api: a.api}}
	ui.OnCleanup(m.profile.http.CloseIdleConnections)
	view := ui.Current()
	submitted := ui.NewSignal("")
	results := ui.NewSignalFunc([]searchResult(nil), nil)
	files := ui.NewSignalFunc([]vodFileHit(nil), nil)
	builtinQuery := ui.NewSignal("")
	searched := ui.NewSignal(false)
	chosen := ui.NewSignal[*searchGroup](nil)
	var reply *vodSearchResult
	var current context.Context
	stop := func() {
		if m.cancel != nil {
			m.cancel()
			m.cancel = nil
		}
		current = nil
		t.busy.Set(false)
	}
	clear := func() {
		stop()
		chosen.Set(nil)
		submitted.Set("")
		results.Set(nil)
		files.Set(nil)
		builtinQuery.Set("")
		searched.Set(false)
		t.status.Set("")
		reply = nil
	}
	submit := func() {
		if t.ctx.Err() != nil {
			return
		}
		word := normalizeSearchQuery(query.Peek())
		if word == "" || len(word) > 512 {
			t.status.Set("请输入有效的搜索关键词")
			return
		}
		clear()
		ctx, cancel := context.WithCancel(t.ctx)
		current, m.cancel = ctx, cancel
		submitted.Set(word)
		t.busy.Set(true)
		t.status.Set("正在读取本机订阅…")
		shelf.change(func(store *tvbox.Store) error { _, err := store.AddSearchHistory(word); return err }, func(st tvbox.State) {
			if ctx.Err() != nil || current != ctx {
				return
			}
			publish := func(res *vodSearchResult, err error, final bool) {
				view.Post(func() {
					if current != ctx || ctx.Err() != nil || a.api != m.profile.api {
						return
					}
					if final {
						stop()
					}
					if err != nil {
						t.status.Set(err.Error())
						return
					}
					// A progress-only update must not reset an open source list.
					if reply == nil || len(reply.sources) != len(res.sources) {
						var items []searchResult
						for _, g := range res.groups {
							items = append(items, g.items...)
						}
						results.Set(mergeSearchResults(nil, items))
					}
					if reply == nil || len(reply.files) != len(res.files) {
						files.Set(res.files)
					}
					reply = res
					if final {
						searched.Set(len(res.files) == 0 || len(res.groups) > 0)
						t.status.Set(res.summary())
						if res.offerBuiltinSearch() {
							builtinQuery.Set(word)
						}
					} else {
						t.status.Set(res.progress())
					}
				})
			}
			go func() {
				subs := tvbox.NewStore(dir).LoadState()
				res, err := m.profile.searchStream(ctx, subs, word, st.Libraries, func(r *vodSearchResult) { publish(r, nil, false) })
				publish(res, err, true)
			}()
		})
	}
	if auto && query.Peek() != "" {
		view.Post(submit)
	}
	if a.mobileConfig != nil {
		// Submitting a new keyword replaces an in-flight search.
		searchField(query, ui.NewSignal(false), submit, func() {}, clear)
	} else {
		ui.Row().Style(rowStyle).Children(func() {
			ui.TextInput(query).Autocorrect(false).OnSubmit(submit).Label("搜索关键词").Placeholder("搜索电影、电视剧…").Style(equalCellStyle, s.MinHeight(48))
			ui.Show(func() bool { return query.Get() != "" || submitted.Get() != "" }, func() { ui.Button("清除").Style(touchStyle).OnClick(func() { query.Set(""); clear() }) })
			ui.PrimaryButton("搜索").Style(touchStyle).OnClick(submit)
		})
	}
	ui.ScrollView().Style(scrollBodyStyle).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(func() {
			shelf.feedback()
			ui.Dynamic(func() {
				if word := builtinQuery.Get(); word != "" {
					ui.Button("在内置 PandaTV 搜索「" + word + "」").Style(touchStyle).OnClick(func() { a.openPanda(word) })
				}
			})
			ui.Show(func() bool { return submitted.Get() == "" }, func() {
				ui.Text("搜索本机点播订阅和已加入联搜的媒体库。关键词仅保存在本机当前账号下。").Style(mutedStyle)
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					ui.Button("管理点播订阅").Style(touchStyle).OnClick(func() { a.router.Push("/tvbox-browse?local=1") })
					ui.Button("添加联搜媒体库").Style(touchStyle).OnClick(func() { a.router.Push("/tvbox-library") })
				})
				pick := func(q string) { query.Set(q); submit() }
				shelf.controls(pick)
				a.discoverPanel(dir, false, pick)
			})
			ui.Show(func() bool { return t.status.Get() != "" }, func() { ui.Text(t.status).Style(mutedStyle) })
			ui.Show(t.busy, func() {
				ui.Button("停止搜索").Style(touchStyle).OnClick(func() { stop(); t.status.Set("已停止，保留已返回的结果") })
			})
			ui.Dynamic(func() {
				hits := files.Get()
				if len(hits) == 0 {
					return
				}
				ui.Textf("媒体库文件 · %d", len(hits)).Style(titleStyle)
				vodRows(hits, func(hit vodFileHit) {
					ui.Button(hit.entry.Name + " · " + hit.lib.Name).Style(touchStyle).OnClick(func() { a.router.Push("/tvbox-library?file=" + a.vodNav.push(vodPageEntry{file: &hit})) })
				})
			})
			a.resultPanel(submitted, results, t.busy, searched, func() { query.Set(submitted.Peek()); submit() }, func(groups []searchGroup) {
				if reply != nil {
					m.searchCards(groups, reply, chosen, a.openLocalFilm)
				}
			})
		})
	})
}

func (m *vodManager) resultCards(groups []searchGroup, r *vodSearchResult, open func(vodHit, []vodHit)) {
	m.searchCards(groups, r, ui.NewSignal[*searchGroup](nil), open)
}
func (m *vodManager) searchCards(groups []searchGroup, r *vodSearchResult, chosen *ui.Signal[*searchGroup], open func(vodHit, []vodHit)) {
	ui.Dynamic(func() {
		var group *searchGroup
		if selected := chosen.Get(); selected != nil {
			if i := slices.IndexFunc(groups, func(g searchGroup) bool { return g.key == selected.key }); i >= 0 {
				group = &groups[i]
			}
		}
		if group != nil {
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
