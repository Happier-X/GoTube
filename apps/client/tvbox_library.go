package main

import (
	"context"
	"net/http"
	"net/url"
	"path"
	"runtime"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type libraryRequest struct {
	origin string
	base   http.RoundTripper
	live   bool
}

func (l libraryRequest) RoundTrip(r *http.Request) (*http.Response, error) {
	allowed := r.Method == "PROPFIND" || r.Method == "POST"
	if l.live {
		allowed = r.Method == http.MethodGet
	}
	if r.URL.Scheme != "https" || r.URL.Host != l.origin || r.URL.User != nil || r.URL.RawQuery != "" ||
		!allowed || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" || r.Response != nil {
		return nil, errCMS
	}
	resp, err := l.base.RoundTrip(r)
	if err == nil && l.live && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, errCMS
	}
	return resp, err
}

type libraryPage struct {
	lib          tvbox.RemoteLibrary
	dir, keyword string
	items        []tvbox.RemoteEntry
	groups       []tvbox.LiveGroup
	sources      []tvbox.LiveSource
	depots       []tvbox.Depot
	depotURL     string
	subscription tvbox.Subscription
	switched     bool
	selected     *tvbox.LiveSource
	line         *liveLine
}

type libraryPlayback struct {
	danmaku              string
	title, media, remote string
	headers              map[string]string
	tracks               []tvSubtitle
	live                 bool
}

func publicLibrary(raw string, kind tvbox.RemoteKind) (tvbox.RemoteLibrary, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || !cmsMediaURL(raw) || len(raw) > 2048 || u.Port() != "" || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery ||
		(kind != tvbox.RemoteOpenList && kind != tvbox.RemoteWebDAV && kind != livePlaylist) {
		return tvbox.RemoteLibrary{}, errCMS
	}
	if kind != livePlaylist {
		raw = strings.TrimRight(raw, "/")
	}
	return tvbox.RemoteLibrary{BaseURL: raw, Kind: kind, Name: u.Host, RootPath: "/"}, nil
}

func (p *libraryPage) fetch(ctx context.Context, httpClient *http.Client, file string) (*libraryPlayback, error) {
	lib, err := publicLibrary(p.lib.BaseURL, p.lib.Kind)
	if err != nil {
		return nil, err
	}
	if lib.Kind == livePlaylist {
		if p.line != nil {
			return p.line.play(ctx)
		}
		return nil, p.fetchLive(ctx, httpClient)
	}
	scoped := *httpClient
	scoped.Transport = libraryRequest{lib.Name, httpClient.Transport, false}
	client := tvbox.NewLibraryReader(&scoped)
	if file != "" {
		result, e := client.PlayRemote(ctx, lib, file)
		if e != nil || result == nil || len(result.Headers) != 0 || !cmsMediaURL(result.URL) {
			return nil, errCMS
		}
		return &libraryPlayback{title: path.Base(file), media: result.URL, tracks: subtitleTracks(result.Subs)}, nil
	}
	var rows []tvbox.RemoteEntry
	if p.keyword != "" {
		rows, err = client.SearchRemote(ctx, lib, p.keyword)
	} else {
		rows, err = client.BrowseRemote(ctx, lib, p.dir)
	}
	if err != nil {
		return nil, err
	}
	p.items = nil
	for _, entry := range rows {
		if entry.Name != "" && entry.Path != "" && len(entry.Path) <= 4096 && strings.HasPrefix(entry.Path, "/") && path.Clean(entry.Path) == entry.Path && entry.Path != p.dir {
			p.items = append(p.items, entry)
		}
	}
	return nil, nil
}

func (a *app) libraryBrowser(liveOnly bool) {
	a.libraryBrowserFor(liveOnly, nil)
}
func (a *app) libraryBrowserFor(liveOnly bool, hit *vodFileHit) {
	address, keyword := ui.NewSignal(""), ui.NewSignal("")
	t := a.task()
	var initial *libraryPage
	if hit != nil {
		initial = &libraryPage{lib: hit.lib, dir: path.Dir(hit.entry.Path), items: []tvbox.RemoteEntry{hit.entry}}
	}
	page := ui.NewSignal(initial)
	play := ui.NewSignal[*libraryPlayback](nil)
	limit := ui.NewSignal(50)
	shelf := a.newLiveShelf(t)
	var searches *vodSearchShelf
	if !liveOnly {
		searches = a.newSearchShelf(t)
	}
	load := func(next libraryPage, file string) {
		if t.busy.Peek() {
			return
		}
		t.status.Set("")
		t.busy.Set(true)
		ctx, cancel := context.WithTimeout(t.ctx, 20*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			hc := newCMSHTTP()
			defer hc.CloseIdleConnections()
			video, err := next.fetch(ctx, hc, file)
			var state *tvbox.State
			var saveErr error
			if err == nil && ctx.Err() == nil && next.subscription.URL != "" && next.selected == nil && video == nil {
				state, saveErr = next.rememberLive(shelf.dir)
			}
			return func() {
				t.busy.Set(false)
				if saveErr != nil {
					t.status.Set("直播已打开，但无法保存订阅或选仓记录")
				} else if state != nil {
					shelf.state.Set(state)
				}
				if err != nil {
					t.status.Set("媒体库无法访问或需要登录，请检查地址和访问权限")
					if next.lib.Kind == livePlaylist {
						t.status.Set("无法读取直播列表或没有可用的 HTTPS 频道")
						if next.line != nil {
							t.status.Set("当前线路无法播放，请尝试其他线路")
						} else if next.depotURL != "" && next.selected == nil {
							t.status.Set("未能切换到可用仓库，已保留原目录")
						}
					}
					return
				}
				if video != nil {
					if problem := platformMediaURLProblem(video.media, c.base); problem != "" {
						t.status.Set(problem)
						return
					}
					play.Set(video)
					return
				}
				if next.lib.Kind == livePlaylist {
					keyword.Set("")
				}
				limit.Set(50)
				page.Set(&next)
			}
		})
	}
	if hit != nil {
		ui.Current().Post(func() {
			if t.ctx.Err() == nil {
				load(*initial, hit.entry.Path)
			}
		})
	}
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		if runtime.GOOS != "android" {
			a.backButton()
		}
		ui.Dynamic(func() {
			canLive := runtime.GOOS != "android" || (a.mobileConfig != nil && a.mobileConfig.Get().CanWatchLive)
			if !canLive && page.Get() != nil && page.Get().lib.Kind == livePlaylist {
				ui.Text("当前账号没有直播权限")
				return
			}
			if video := play.Get(); video != nil {
				if video.live && !canLive {
					ui.Text("当前账号没有直播权限")
					return
				}
				prefs := a.store.loadSettings()
				prefs.IntroSeconds, prefs.OutroSeconds = 0, 0
				a.defaultPlayer(prefs, video, func() { play.Set(nil) }, func() {
					chrome := libraryChrome(video.title)
					selected := ui.NewSignal(video.media)
					if runtime.GOOS == "windows" && video.live && len(video.headers) > 0 {
						a.playHeaderMedia(video, prefs, chrome)
					} else if !video.live {
						chrome.quality = &episodeQuality{play: ui.NewSignal(true)}
						ui.Dynamic(func() {
							a.playVODMedia(video, selected.Get(), 0, prefs, nil, chrome, func(st videoState) {
								if st.Ready && !st.Ended {
									chrome.quality.remember(st.PositionMS)
								}
							})
						})
					} else {
						a.playVideoWithSettings(video.media, 0, prefs, video.live, nil, chrome, func(videoState) {})
					}
					ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
						ui.ScrollView().Style(scrollBodyStyle).Children(func() {
							ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
								ui.Button("返回目录").Style(touchStyle).OnClick(func() { play.Set(nil) })
								ui.Text(video.title).Style(titleStyle)
								if video.live {
									return
								}
								a.variantPicker(video.media, selected, true)
								a.libraryTracks(chrome, video.tracks)
								if runtime.GOOS == "windows" {
									a.externalPlayers(video.media, video.title)
								}
								a.castTools(ui.NewSignal(video.media), video.title, newCastTarget())
							})
						})
					})
				})
				return
			}
			ui.ScrollView().Style(scrollBodyStyle).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(12)).Children(func() {
					t.feedback()
					ui.Dynamic(func() {
						p := page.Get()
						if p == nil {
							if liveOnly {
								ui.Text("直播订阅").Style(titleStyle)
							} else {
								ui.Text("连接免登录媒体库").Style(titleStyle)
							}
							ui.Text("请输入受信任的公网 HTTPS 地址。请勿输入密码、令牌或带查询参数的链接。直播多仓订阅会自动尝试列表中的仓库。").Style(mutedStyle)
							ui.TextInput(address).Placeholder("https://example.org/dav").Autocorrect(false).Style(s.Width(s.Fill))
							for _, kind := range []tvbox.RemoteKind{tvbox.RemoteOpenList, tvbox.RemoteWebDAV, livePlaylist} {
								if liveOnly && kind != livePlaylist {
									continue
								}
								if kind == livePlaylist && !canLive {
									continue
								}
								label := "连接 " + kind.Label()
								if kind == livePlaylist {
									label = "打开 TVBox 直播（JSON / M3U / TXT）"
								}
								ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() {
									lib, err := publicLibrary(address.Peek(), kind)
									if err != nil {
										t.status.Set("请输入有效的公网 HTTPS 媒体库地址")
										return
									}
									load(libraryPage{lib: lib, dir: "/"}, "")
								})
							}
							if canLive && shelf.dir != "" {
								shelf.controls(t, address, func(next libraryPage) { load(next, "") })
							}
							return
						}
						ui.Text(p.lib.Name + " · " + p.dir).Style(titleStyle)
						ui.Button("断开连接").Style(touchStyle).Disabled(t.busy).OnClick(func() { page.Set(nil); keyword.Set(""); address.Set(""); t.status.Set("") })
						if p.lib.Kind == livePlaylist {
							if p.subscription.ID != "" {
								ui.Text(p.subscription.Name).Style(titleStyle)
							}
							ui.Button("刷新直播订阅").Style(touchStyle).Disabled(t.busy).OnClick(func() { load(p.reloadLive(p.depotURL), "") })
							liveDepots(p, t.busy, func(next libraryPage) { load(next, "") })
							if p.selected == nil && len(p.sources) > 0 {
								liveSources(p.sources, t.busy, limit, func(src tvbox.LiveSource) {
									next := *p
									next.selected = &src
									load(next, "")
								})
								return
							}
							if p.selected != nil {
								ui.Button("返回直播源").Style(touchStyle).Disabled(t.busy).OnClick(func() {
									keyword.Set("")
									t.status.Set("")
									limit.Set(50)
									next := *p
									next.selected, next.groups = nil, nil
									page.Set(&next)
								})
								ui.Text(p.selected.Name).Style(titleStyle)
							}
							liveDirectory(p.groups, keyword, t.busy, limit, func(line liveLine) {
								next := *p
								next.line = &line
								load(next, "")
							})
							return
						}
						if searches != nil {
							searches.libraryToggle(p.lib)
						}
						if hit != nil && p.dir == path.Dir(hit.entry.Path) {
							ui.Button("浏览所在目录").Style(touchStyle).Disabled(t.busy).OnClick(func() { keyword.Set(""); load(libraryPage{lib: p.lib, dir: p.dir}, "") })
						}
						ui.TextInput(keyword).Placeholder("搜索媒体库文件名").Style(s.Width(s.Fill))
						ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
							ui.Button("搜索").Style(touchStyle).Disabled(t.busy).OnClick(func() {
								load(libraryPage{lib: p.lib, dir: p.dir, keyword: strings.TrimSpace(keyword.Peek())}, "")
							})
							if p.keyword != "" || p.dir != "/" {
								ui.Button("返回目录").Style(touchStyle).Disabled(t.busy).OnClick(func() {
									dir := p.dir
									if p.keyword == "" {
										dir = path.Dir(dir)
									}
									keyword.Set("")
									load(libraryPage{lib: p.lib, dir: dir}, "")
								})
							}
						})
						if len(p.items) == 0 {
							ui.Text("没有找到目录或视频").Style(mutedStyle)
						}
						for _, item := range p.items[:min(limit.Get(), len(p.items))] {
							name := item.Name
							if item.IsDir {
								name = "目录 · " + name
							}
							ui.Button(name).Style(touchStyle).Disabled(t.busy).OnClick(func() {
								if item.IsDir {
									keyword.Set("")
									load(libraryPage{lib: p.lib, dir: item.Path}, "")
									return
								}
								load(*p, item.Path)
							})
						}
						if limit.Get() < len(p.items) {
							ui.Button("显示更多").Style(touchStyle).OnClick(func() { limit.Set(limit.Peek() + 50) })
						}
					})
				})
			})
		})
	})
}
