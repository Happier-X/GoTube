package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"
)

var (
	pageStyle    = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Padding(16), s.Gap(12))
	titleStyle   = s.Of(s.FontSize(20), s.FontWeight(s.Bold))
	mutedStyle   = s.TextColor(s.Palette.TextMuted)
	dangerStyle  = s.TextColor(s.Palette.Danger)
	rowStyle     = s.Of(s.Width(s.Fill), s.Gap(10), s.Align(s.Center))
	touchStyle   = s.Of(s.MinHeight(44), s.Radius(12))
	brandStyle   = s.Of(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(s.Hex("#ff5a65")))
	primaryStyle = s.Of(touchStyle, s.Radius(8), s.Width(s.Fill), s.Background(s.Hex("#c91322")), s.TextColor(s.Hex("#ffffff")))
)

type app struct {
	lounge          loungeHost
	featured        homeBanner
	prepared        *preparedEpisode
	preloadWifi     *ui.Signal[bool]
	chats           map[string][]chatLine
	chatKeys        []string
	cards           cardActions
	win             *mygo.Window
	fullscreen      *ui.Signal[bool]
	exitFullscreen  func()
	router          *ui.Router
	store           sessionStore
	api             *apiClient
	update          releaseUpdateUI
	screen          screenAwake
	mobileConfig    *ui.Signal[androidHomeConfig]
	unread          *ui.Signal[int]
	alerts          *ui.Signal[bool]
	inboxRevision   int
	episodeHistory  *episodeHistory
	vodWatch        vodWatchCache
	vodNav          vodNavigation
	searchWrite     <-chan struct{}
	searchShelf     *ui.Signal[*tvbox.State]
	vodQueue        *vodQueue
	pip             *phonePip
	loginBackground *ui.Signal[string]
	categories      *ui.Signal[[]customCategory]
	specialCount    *ui.Signal[int]

	confirmedPlain  string
	siteURL         *ui.Signal[string]
	username        *ui.Signal[string]
	password        *ui.Signal[string]
	signedIn        *ui.Signal[bool]
	notice          *ui.Signal[string]
	theme           *ui.Signal[mygo.ThemeSource]
	homeModules     *ui.Signal[[]homeModule]
	historyRevision *ui.Signal[int]
	busy            *ui.Signal[bool]

	resultsClient                *apiClient
	driveStream                  string
	cancelSearch                 context.CancelFunc
	exactSearch, aggregateSearch *ui.Signal[bool]
	query, submittedQuery        *ui.Signal[string]
	results                      *ui.Signal[[]searchResult]
	builtinResults               *ui.Signal[[]searchResult]
	searched                     *ui.Signal[bool]
}

func main() {
	configurePlatform()
	if runtime.GOOS == "android" {
		netimage.SetClient(phoneImageClient(http.DefaultTransport))
	}
	mygo.App.WhenReady(func() {
		a := newApp()
		options := mygo.WindowOptions{
			Title:   "GoTube",
			Width:   420,
			Height:  780,
			Content: ui.View(a.view),
		}
		if runtime.GOOS == "windows" {
			options.Width, options.Height = 1240, 820
			options.MinWidth, options.MinHeight = 760, 560
			options.StateKey = "desktop"
		}
		a.win = mygo.NewWindow(options)
		if runtime.GOOS == "windows" {
			a.win.OnLeaveFullScreen(func() {
				a.exitFullscreen = nil
				a.fullscreen.Set(false)
			})
		}
	})
	if err := mygo.App.Run(); err != nil {
		log.Fatal(err)
	}
}

func newApp() *app {
	store := newDeviceStore()
	if err := store.importNSHSession(); err != nil {
		// Legacy storage contains a token. Keep read/parse errors out of logs.
		log.Print("无法导入旧版站点或登录信息")
	}
	saved := store.loadSettings()
	token, err := store.loadToken()
	if err != nil {
		log.Printf("读取登录会话失败：%v", err)
	}

	// Revalidate the stored site for this build channel and retain the input for correction.
	site, siteErr := normalizeSiteURL(saved.SiteURL)
	startNotice := ""
	if siteErr != nil && strings.TrimSpace(saved.SiteURL) != "" {
		site = strings.TrimSpace(saved.SiteURL)
		startNotice = siteErr.Error()
		log.Printf("已保存的站点地址未通过校验，需要重新填写：%v", siteErr)
	}

	a := &app{
		router:         ui.NewRouter("/"),
		update:         newReleaseUpdateUI(saved),
		fullscreen:     ui.NewSignal(false),
		store:          store,
		api:            newAPIClient(site, token),
		siteURL:        ui.NewSignal(site),
		username:       ui.NewSignal(saved.Username),
		password:       ui.NewSignal(""),
		signedIn:       ui.NewSignal(token != "" && siteErr == nil),
		notice:         ui.NewSignal(startNotice),
		busy:           ui.NewSignal(false),
		query:          ui.NewSignal(initialSearchQuery(saved, runtime.GOOS)),
		submittedQuery: ui.NewSignal(""),
		results:        ui.NewSignalFunc[[]searchResult](nil, nil),
		builtinResults: ui.NewSignalFunc[[]searchResult](nil, nil),
		searched:       ui.NewSignal(false),
	}
	a.exactSearch = ui.NewSignal(saved.ExactSearch)
	a.aggregateSearch = ui.NewSignal(saved.AggregateSearch)
	a.historyRevision = ui.NewSignal(0)
	a.homeModules = ui.NewSignalFunc(normalizeHomeModules(saved.HomeModules), nil)
	a.theme = ui.NewSignal(mygo.ThemeDark)
	mygo.Theme.SetSource(mygo.ThemeDark)
	a.bindSession(a.api)
	return a
}

// saveRenewedToken 把 /api/auth/refresh 换到的新 token 写回本地会话。
func (a *app) bindSession(client *apiClient) {
	if runtime.GOOS == "android" {
		client.playbackSettings = a.store
		client.direct = newDirectCatalog()
		client.direct.localJarSession = spiderGeneration.Add(1)
		client.direct.phoneJS = phoneJSProfile(client.base, vodProfileDir(a.store, client.base, a.username.Peek()))
	} else if runtime.GOOS == "windows" && strings.HasPrefix(client.base, "https://") {
		client.direct = newDesktopCatalog()
		client.direct.desktopSite = client.base
		client.direct.engineManager, client.direct.engine = newEngineManager(client)
	}
	client.onRenew = func(token string) {
		a.win.Update(func() {
			if a.api == client && a.signedIn.Get() && a.store.loadSettings().SiteURL == client.base {
				if err := a.store.saveToken(token); err != nil {
					log.Printf("保存续期会话失败：%v", err)
				}
			}
		})
	}
}

// view 是窗口的根视图：一个 Router，页面与控件都在 main.go 里。
func (a *app) view() {
	dark := ui.DarkTheme().WithAccent(s.Hex("#ff5a65"))
	dark.Background = s.Hex("#0a0b0e")
	dark.Surface = s.Hex("#14171f")
	view := ui.Current()
	fullscreenTheme := ui.DarkTheme().WithAccent(s.Hex("#ff5a65"))
	fullscreenTheme.Background = s.Hex("#000000")
	ui.Effect(func() {
		if a.fullscreen.Get() {
			view.SetTheme(fullscreenTheme)
		} else {
			view.SetTheme(dark)
		}
	})
	a.fullscreenBackShortcut(runtime.GOOS)
	if runtime.GOOS == "android" && previewLANHTTP != "1" {
		a.startReleaseUpdates()
	}

	ui.Column().Style(s.Of(s.Width(s.Fill), s.Height(s.Fill))).Children(func() {
		ui.Show(a.signedIn, a.signedInRoutes, a.accountPage)
	})
}

func (a *app) fullscreenBackShortcut(platform string) {
	ui.Show(a.fullscreen, func() {
		key := ui.KeyBack
		if platform == "windows" || platform == "android" {
			// MyGo's Android surface offers Escape before the route's Back.
			key = ui.KeyEscape
		}
		ui.Shortcut(0, key, func() {
			if a.exitFullscreen != nil {
				a.exitFullscreen()
			}
		})
	})

}

func (a *app) signedInRoutes() {
	if runtime.GOOS == "windows" {
		a.engineDialogs()
	}
	ui.OnCleanup(func() {
		a.lounge.stop()
		a.vodNav = vodNavigation{}
		a.searchShelf = nil
		if a.vodQueue != nil {
			a.vodQueue.close()
			a.vodQueue = nil
		}
	})
	if runtime.GOOS == "android" {
		a.chats = make(map[string][]chatLine)
		ui.OnCleanup(func() { a.chats = nil; a.chatKeys = nil })
		a.mobileConfig = ui.NewSignal(androidHomeConfig{})
		a.unread = ui.NewSignal(0)
		a.bindPhonePip()
		a.inboxAlerts()
		a.episodeHistory = newEpisodeHistory(a.store, a.api.base, a.username.Peek())
		ui.OnCleanup(func() { a.episodeHistory = nil })
		ui.Dynamic(func() {
			if a.mobileConfig.Get().hasInbox() {
				a.loadUnread()
			}
		})
		a.categories = ui.NewSignalFunc([]customCategory(nil), nil)
		a.specialCount = ui.NewSignal(0)
		scope := &sourceScope{}
		prefs := a.store.loadSettings()
		if prefs.SpecialSite == a.api.base {
			scope.until.Store(prefs.SpecialUntil)
		}
		a.api.scope = scope
		a.api.restorePhoneCache(a.store, a.username.Peek())
		a.bindVideoNetwork()
		a.load(func(ctx context.Context, c *apiClient) func() {
			err := scope.load(ctx, c)
			home := scope.home.Load()
			return func() {
				if home != nil {
					cfg := *home
					if cfg.WatchRoom.ServerType == "external" {
						cfg.externalRoomPending = cfg.WatchRoom.Enabled
						cfg.WatchRoom.Enabled = false
					}
					a.mobileConfig.Set(cfg)
				}
				if err != nil {
					if errors.Is(err, errSiteWarning) {
						a.notice.Set(errSiteWarning.Error())
						a.signedIn.Set(false)
						return
					}
					a.specialCount.Set(-1)
					return
				}
				a.categories.Set(scope.categories)
				a.specialCount.Set(len(*scope.keys.Load()))
			}
		})
		a.siteAnnouncement()
		a.cardActions()
		// External rooms are visible only after successful auth. Do not retain
		// credentials in the navigation state or block the other tabs.
		ui.Dynamic(func() {
			cfg := a.mobileConfig.Get()
			if cfg.WatchRoom.ServerType == "external" && !cfg.WatchRoom.Enabled && cfg.externalRoomPending {
				a.load(func(ctx context.Context, c *apiClient) func() {
					_, err := requestJSON[struct{}](ctx, c, "/api/watch-room-auth")
					return func() { cfg.WatchRoom.Enabled = err == nil; cfg.externalRoomPending = false; a.mobileConfig.Set(cfg) }
				})
			}
		})
		ui.OnCleanup(func() { a.setVideoFullscreen(false) })
	}
	if runtime.GOOS == "android" {
		a.androidBackShortcut()
	}
	a.router.View(func(r *ui.Route) {
		switch {
		case r.Match("/"):
			r.Title("GoTube")
			a.homePage()
		case runtime.GOOS == "android" && r.Match("/under"):
			a.subpage("特殊源", func() {
				ui.Show(func() bool { return a.router.Path() == r.Path() && !a.api.scope.enabled() }, func() { ui.Text("特殊源已关闭") }, a.specialSearch)
			})
		case runtime.GOOS == "android" && (r.Match("/under/favorites") || r.Match("/under/history")):
			favorite := r.Match("/under/favorites")
			a.subpage("特殊源", func() {
				if a.api.scope.enabled() {
					a.scopedLibrary(favorite, true)
				} else {
					ui.Text("特殊源已关闭")
				}
			})
		case runtime.GOOS == "android" && r.Match("/custom"):
			a.customPage()
		case r.Match("/browse/{kind}"):
			a.browsePage(r.Param("kind"))
		case runtime.GOOS == "android" && r.Match("/tv-access"):
			a.androidPlaybackWhileVisible(r.Path(), func() { a.subpage("电视访问", a.tvAccess) })
		case runtime.GOOS == "android" && r.Match("/me"):
			r.Title("我的")
			a.phoneTabPage("/me", a.phoneProfile)
		case runtime.GOOS == "android" && r.Match("/settings"):
			r.Title("设置")
			a.androidPlaybackWhileVisible(r.Path(), func() { a.phoneTabPage("/settings", a.phoneSettings) })
		case runtime.GOOS == "android" && r.Match("/scan-login"):
			a.androidPlaybackWhileVisible(r.Path(), func() { a.subpage("扫码授权", a.scanLogin) })
		case runtime.GOOS == "android" && r.Match("/notifications"):
			a.androidPlaybackWhileVisible(r.Path(), func() { a.subpage("通知中心", a.notificationPage) })
		case runtime.GOOS == "android" && r.Match("/security"):
			a.subpage("账号安全", func() { a.securityPage("") })
		case runtime.GOOS == "android" && r.Match("/admin/site") && a.mobileConfig.Peek().canAdmin():
			a.androidPlaybackWhileVisible(r.Path(), func() { a.subpage("站点与用户组", a.adminSite) })
		case runtime.GOOS == "android" && r.Match("/admin/users"):
			a.subpage("用户管理", a.manageUsers)
		case runtime.GOOS == "android" && r.Match("/admin/devices") && a.mobileConfig.Peek().canAdmin():
			a.subpage("用户设备", func() { a.securityPage(r.Query("username")) })
		case runtime.GOOS == "android" && r.Match("/phone-play/{key}"):
			a.androidPlaybackWhileVisible(r.Path(), func() { a.subpage("本机播放", func() { a.phoneDownloads(r.Param("key")) }) })
		case runtime.GOOS == "android" && r.Match("/drive-watch"):
			a.androidPlaybackWhileVisible(r.Path(), func() { a.subpage("网盘播放", a.driveWatch) })
		case runtime.GOOS == "android" && r.Match("/drive-video"):
			a.androidPlaybackWhileVisible(r.Path(), func() { a.subpage("网盘与本机视频", a.driveVideos) })
		case r.Match("/drive-companion"):
			ui.Show(r.Active, func() { a.subpage("网盘伴侣", a.driveCompanion) })
		case r.Match("/drive-folders"):
			ui.Show(r.Active, func() { a.subpage("网盘目录", a.driveFolders) })
		case r.Match("/phone-downloads"):
			ui.Show(r.Active, func() {
				a.subpage("本机下载", func() { ui.Dynamic(func() { a.downloadTabs(r.Query("local") != "") }) })
			})
		case runtime.GOOS == "android" && r.Match("/downloads"):
			a.subpage("离线任务", a.downloadList)
		case r.Match("/account"):
			r.Title("我的")
			a.subpage("我的", a.accountPage)
		case r.Match("/favorites"):
			r.Title("收藏")
			a.subpage("我的收藏", func() { a.libraryTabs(true, r) })
		case r.Match("/history"):
			r.Title("观看历史")
			a.subpage("观看历史", func() { a.libraryTabs(false, r) })
		case r.Match("/search"):
			r.Title("搜索")
			search := func() { ui.Dynamic(func() { a.searchPageFor(a.vodNav.find(r.Query("local"))) }) }
			if runtime.GOOS == "android" {
				a.mobileBrowseShell("搜索", search)
			} else {
				search()
			}
		case r.Match("/detail/local/{key}/vod"), r.Match("/play/local/{key}/vod/start"):
			e := a.vodNav.find(r.Param("key"))
			title := "详情"
			if e != nil && (e.cursor.film != nil || e.resume) {
				title = "播放"
			}
			r.Title(title)
			ui.Show(r.Active, func() {
				if title == "播放" {
					a.localFilmPage(e)
				} else {
					a.subpage(title, func() { a.localFilmPage(e) })
				}
			})
		case runtime.GOOS == "android" && (r.Match("/featured") || r.Match("/detail/douban/{id}")):
			r.Title("播放")
			banner := a.featured
			ui.Column().Style(pageStyle, s.Of(s.Padding(0), s.Gap(0))).Children(func() {
				if r.Path() == "/featured" {
					a.featuredDetail(banner, r.Active)
				} else {
					a.catalogDetail(r.Param("id"), doubanInfo{}, r.Active)
				}
			})
		case r.Match("/featured"):
			r.Title("详情")
			a.subpage("详情", func() { a.featuredDetail(a.featured, r.Active) })
		case r.Match("/detail/{source}/{id}"):
			r.Title("详情")
			a.subpage("详情", func() { a.detailPage(r.Param("id"), r.Param("source"), r.Active) })
		case r.Match("/play/{source}/{id}/{index}") || (runtime.GOOS == "android" && r.Match("/play/{source}/{id}")):
			r.Title("播放")
			a.playPage(r)
		case r.Match("/panda"):
			r.Title("PandaTV")
			ui.Show(r.Active, func() {
				ui.Dynamic(func() {
					var word string
					if e := a.vodNav.find(r.Query("pick")); e != nil {
						word = e.query
					}
					a.pandaPage(word)
				})
			})
		case r.Match("/dongpian"):
			r.Title("懂片帝")
			ui.Show(r.Active, a.dpPage)
		case r.Match("/tvbox-library"):
			a.subpage("远程媒体库", func() {
				ui.Dynamic(func() {
					var hit *vodFileHit
					if e := a.vodNav.find(r.Query("file")); e != nil {
						hit = e.file
					}
					a.libraryBrowserFor(false, hit)
				})
			})
		case r.Match("/tvbox-browse"), r.Match("/tvbox-vod"):
			browse := func() { ui.Dynamic(func() { a.sourceBrowser(r.Query("local") != "" || r.Path() == "/tvbox-vod") }) }
			if runtime.GOOS == "android" {
				a.subpage("影视片源", browse)
			} else {
				a.desktopBrowseShell(browse)
			}
		case r.Match("/tvbox"):
			a.subpage("TVBox 订阅", a.tvboxPage)
		case runtime.GOOS == "android" && r.Match("/source-search"):
			a.subpage("源站寻片", func() { a.siteCatalog("源站寻片", sourceSearchEndpoint, false) })
		case r.Match("/short-drama"):
			r.Title("短剧")
			a.shortDramaPage()
		case r.Match("/shorts"):
			r.Title("短剧")
			a.shortDramaPage()
		case runtime.GOOS == "android" && r.Match("/short/{source}/{id}"):
			a.androidPlaybackWhileVisible(r.Path(), func() {
				if r.Param("source") == shortDramaSource {
					a.retiredDrama()
					return
				}
				a.resumeShort(r.Param("source"), r.Param("id"))
			})
		case runtime.GOOS == "android" && r.Match("/watch-room"):
			a.androidPlaybackWhileVisible(r.Path(), func() { a.mobileBrowseShell("观影室", a.roomPage) })
		case r.Match("/live"), r.Match("/web-live"), r.Match("/web-live/watch"):
			r.Title("电视直播")
			if runtime.GOOS == "android" {
				a.mobileBrowseShell("电视直播", func() { a.liveTabs(r) })
			} else {
				a.liveTabs(r)
			}
		case r.Match("/live/channels"):
			r.Title("频道")
			a.subpage("频道列表", func() {
				if runtime.GOOS == "android" {
					a.androidPlaybackWhileVisible(r.Path(), func() { a.mobileTV(r.Query("source"), r.Query("channel")) })
				} else {
					a.livePage(r.Query("source"))
				}
			})
		default:
			ui.Text("页面不存在").Style(mutedStyle)
		}
	}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Grow(1), s.MinHeight(0))
}

// accountPage 是站点地址配置与登录页。
func (a *app) accountPage() {
	if runtime.GOOS == "android" {
		ui.Show(func() bool { return !a.signedIn.Get() && a.notice.Get() == errSiteWarning.Error() }, a.siteWarning, a.accountForm)
		return
	}
	a.accountForm()
}

func (a *app) accountForm() {
	if runtime.GOOS == "android" && !a.signedIn.Peek() {
		a.loginBackground = ui.NewSignal("")
		phoneBackground(a.loginBackground.Get)
	}
	ui.ScrollView().Style(s.Width(s.Fill), s.Height(s.Fill)).Children(func() {
		form := ui.Column().Style(pageStyle)
		if runtime.GOOS == "windows" {
			form.Style(s.MaxWidth(680), s.AlignSelf(s.Center))
		}
		form.Children(func() {
			ui.Show(a.signedIn, func() {
				a.backButton()
				ui.Column().Style(sectionStyle).Children(func() {
					ui.Text(func() string { return firstNonempty(a.username.Get(), "站点单密码模式") }).Style(titleStyle)
					ui.Text(a.api.base).Style(mutedStyle)
					a.homeNav()
					a.tvboxEntry()
				})
				if runtime.GOOS == "android" {
					a.phoneSettings()
				} else {
					ui.Text("本地设置").Style(titleStyle)
					ui.Column().Style(sectionStyle).Children(a.preferences)
					ui.Column().Style(sectionStyle).Children(func() { ui.Text("片源与订阅").Style(titleStyle); a.vodSettings() })
					ui.Column().Style(sectionStyle).Children(func() {
						ui.Text("通用与首页设置").Style(titleStyle)
						a.syncPreferences()
					})
				}
				ui.Button("退出登录").Style(touchStyle, s.Width(s.Fill)).OnClick(a.signOut)
			}, func() {
				ui.Text("GoTube").Style(brandStyle)
				ui.Text("登录").Style(titleStyle)
				sitePlaceholder := "https://站点或 http://局域网 IP"
				if runtime.GOOS == "windows" {
					sitePlaceholder = "https://站点"
				}
				ui.TextInput(a.siteURL).Placeholder(sitePlaceholder).Autocorrect(false).
					ReadOnly(a.busy).Label("站点地址").Style(s.Width(s.Fill), s.MinHeight(48), s.Radius(8))
				ui.TextInput(a.username).
					Placeholder("用户名（站点单密码模式可留空）").
					Autocorrect(false).ReadOnly(a.busy).Label("用户名").Style(s.Width(s.Fill), s.MinHeight(48), s.Radius(8))
				ui.TextInput(a.password).
					Placeholder("密码").
					Password(true).ReadOnly(a.busy).OnSubmit(a.signIn).Label("密码").Style(s.Width(s.Fill), s.MinHeight(48), s.Radius(8))
				ui.PrimaryButton("登录").Style(primaryStyle).Disabled(a.busy).OnClick(func() {
					a.signIn()
				})
				if runtime.GOOS == "android" {
					a.loginMethods()
				}
			})

			if runtime.GOOS == "android" && previewLANHTTP != "1" {
				a.releaseUpdateControls()
			}
			a.noticeLine()
			ui.Show(a.busy, func() {
				ui.Text("请求中…").Style(mutedStyle)
			})
		})
	})
}

func (a *app) searchPageFor(entry *vodPageEntry) {
	const combined = "站点 + PandaTV"
	initial := combined
	var localQuery *ui.Signal[string]
	if entry != nil {
		initial = localVOD
		localQuery = ui.NewSignal(entry.query)
	}
	selected := ui.NewSignal(initial)
	auto := entry != nil
	ui.Column().Style(pageStyle).Children(func() {
		a.backButton()
		a.contentTitle("搜索")
		sourceTabsWithAction(selected, func() {
			word := func() string {
				q := a.query
				if selected.Peek() == localVOD && localQuery != nil {
					q = localQuery
				}
				return q.Peek()
			}
			ui.Button("PandaTV").Style(touchStyle).OnClick(func() { a.openPanda(word()) })
			ui.Button("懂片帝").Style(touchStyle).OnClick(func() { a.openDPSearch(word()) })
		}, combined, localVOD)
		ui.Show(func() bool { return selected.Get() == combined }, a.siteSearch, func() {
			if localQuery == nil {
				localQuery = ui.NewSignal(a.query.Peek())
			}
			a.subscriptionSearch(localQuery, auto)
			auto = false
		})
	})
}

func (a *app) siteSearch() {
	onEdit := func() {}
	ui.Column().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Gap(8)).Children(func() {
		if a.mobileConfig != nil {
			a.mobileSearchField(func() { onEdit() })
		} else {
			ui.Row().Style(rowStyle).Children(func() {
				ui.TextInput(a.query).
					Placeholder("搜索电影、电视剧…").
					Autocorrect(false).
					OnSubmit(func() {
						a.searchNow()
					}).
					OnChange(func() { onEdit() }).Label("搜索").Style(s.Grow(1), s.MinWidth(0), s.MinHeight(48))
				ui.Show(func() bool { return a.query.Get() != "" }, func() {
					ui.Button("清除").Style(touchStyle).Disabled(a.busy).OnClick(func() {
						a.query.Set("")
						a.submittedQuery.Set("")
						a.clearResultLists()
						a.searched.Set(false)
						a.notice.Set("")
						onEdit()
					})
				})
				ui.PrimaryButton("搜索").Style(touchStyle).Disabled(a.busy).OnClick(func() {
					a.searchNow()
				})
			})
		}

		if a.mobileConfig != nil {
			ui.ScrollView().Style(scrollBodyStyle).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
					a.searchHints(&onEdit)
					a.noticeLine()
					a.searchResultsView()
				})
			})
			return
		}
		a.searchHints(&onEdit)
		a.noticeLine()

		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(10)).Children(a.searchResultsView)
		})
	})
}

func (a *app) resultCard(item searchResult) {
	if item.builtin != nil {
		meta := strings.Join(compactPlaybackMeta(item.SourceName, item.Year, item.Remarks), " · ")
		posterCard(item.Title, meta, item.Poster, func() { a.openSearchChoice(item, nil) })
		return
	}
	meta := make([]string, 0, 3)
	if item.SourceName != "" {
		meta = append(meta, item.SourceName)
	}
	if item.Year != "" && item.Year != "unknown" {
		meta = append(meta, item.Year)
	}
	if item.Remarks != "" {
		meta = append(meta, item.Remarks)
	}
	if a.mobileConfig != nil {
		open := func() { a.openWatch(item, false) }
		phoneBadges{source: item.SourceName, year: item.Year, episodes: len(item.Episodes)}.card(item.Title, strings.Join(compactPlaybackMeta(item.Year, item.Remarks), " · "), item.Poster, 2.0/3, -1, open, a.holdCard(item, false, open))
		return
	}
	posterCard(item.Title, strings.Join(meta, " · "), item.Poster, func() {
		a.openDetail(item.Source, item.ID)
	})
}

// detailPage 取 /api/detail，展示分集入口。
func (a *app) detailPage(id, source string, active func() bool) {
	if source == shortDramaSource {
		a.retiredDrama()
		return
	}
	if source == "douban" {
		a.catalogDetail(id, doubanInfo{}, active)
		return
	}
	if source == "" {
		ui.Text("缺少 source 参数，无法取详情").Style(dangerStyle)
		return
	}

	ui.Column().Style(pageStyle).Children(func() {
		a.backButton()
		a.loadDetail(source, id, false, "加载详情中…", func(d *searchResult) { a.detailBody(d, active) })
	})
}

func (a *app) loadDetail(source, id string, fresh bool, loading string, render func(*searchResult), loadingHeader ...func()) {
	a.loadDetailForEpisode(source, id, fresh, -1, loading, render, loadingHeader...)
}
func (a *app) loadDetailForEpisode(source, id string, fresh bool, index int, loading string, render func(*searchResult), loadingHeader ...func()) {
	reload := ui.NewSignal(0)
	ui.Dynamic(func() {
		reload.Get()
		detail := ui.NewSignal[*searchResult](nil)
		problem := ui.NewSignal[error](nil)
		ui.Dynamic(func() {
			info, err := detail.Get(), problem.Get()
			if info == nil && len(loadingHeader) > 0 {
				loadingHeader[0]()
			}
			switch {
			case err != nil:
				ui.Text(humanError(err)).Style(dangerStyle)
				ui.Button("重试").Style(touchStyle).OnClick(func() { reload.Set(reload.Get() + 1) })
			case info == nil:
				ui.Text(loading).Style(mutedStyle)
			default:
				render(info)
			}
		})
		a.load(func(ctx context.Context, client *apiClient) func() {
			info, err := client.detail(ctx, source, id, fresh)
			if err == nil && index >= 0 && client.direct != nil && (len(info.spiderEpisodes) > 0 || info.cmsBackupAPI != "") {
				err = client.resolveTVBoxEpisode(ctx, &info, index)
			}
			return func() {
				if err != nil {
					problem.Set(err)
				} else {
					detail.Set(&info)
				}
			}
		})
	})
}

func (a *app) detailBody(detail *searchResult, active func() bool) {
	a.renderDetail(detail, nil, ui.NewSignal(false), active, func() {
		ui.Dynamic(func() {
			sourceChoices(detail, a.results.Get(), func(item searchResult) {
				a.router.Replace(detailPath(item.Source, item.ID))
			})
		})
	})
}

func (a *app) renderDetail(detail *searchResult, info *ui.Signal[*doubanInfo], expanded *ui.Signal[bool], active func() bool, renderSources func()) {
	meta := make([]string, 0, 3)
	if detail.SourceName != "" {
		meta = append(meta, detail.SourceName)
	}
	if detail.Year != "" && detail.Year != "unknown" {
		meta = append(meta, detail.Year)
	}
	if detail.TypeName != "" {
		meta = append(meta, detail.TypeName)
	}
	resume := a.detailProgress(detail, active)
	var episodes *phoneEpisodeView
	if a.mobileConfig != nil && len(detail.Episodes) > 0 {
		episodes = a.phoneEpisodes(detail, -1, false)
		if storage := a.mobileConfig.Peek().StorageType; storage != "" && storage != "localstorage" && !detail.short && detail.Source != "directplay" && detail.Source != "" && detail.ID != "" && a.api != nil {
			ctx, cancel := context.WithCancel(context.Background())
			ui.OnCleanup(cancel)
			go a.api.videoSkip(ctx, detail.Source, detail.ID)
		}
	}
	padding := 0
	if info != nil {
		padding = 16
	}
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(10)).Children(func() {
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(padding), s.Gap(12)).Children(func() {
				if a.mobileConfig != nil {
					status := detail.Remarks
					if status == "" && len(detail.Episodes) > 1 {
						status = fmt.Sprintf("共 %d 集", len(detail.Episodes))
					}
					if info == nil {
						catalogHeader(detail.Title, detail.Poster, detail.Year, detail.TypeName, status, nil)
					} else {
						ui.Dynamic(func() {
							v := info.Get()
							catalogHeader(detail.Title, firstNonempty(v.posterURL(), detail.Poster), firstNonempty(v.Year, detail.Year), detail.TypeName, status, v)
						})
					}
					progressCaption(resume)

				} else {
					a.mediaRow(detail.Title, strings.Join(meta, " · "), detail.Poster, nil)
				}
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					if episodes != nil {
						a.phonePlayAction(detail, episodes, resume)
					} else if len(detail.Episodes) > 0 {
						ui.PrimaryButton(func() string {
							if resume.Get().Index > 0 {
								return "继续播放"
							}
							return "立即播放"
						}).Style(touchStyle).OnClick(func() {
							record := resume.Get()
							a.openPlayback(*detail, max(0, record.Index-1), record.restartOrResume())
						})
					}
					a.aiButton(detail, 0)
					a.favoriteButton(detail)
				})
				if a.mobileConfig != nil {
					if info == nil {
						catalogSynopsis(plainDescription(detail.Desc), expanded)
					} else {
						ui.Dynamic(func() {
							v := info.Get()
							catalogSynopsis(plainDescription(firstNonempty(v.Intro, detail.Desc)), expanded)
							catalogCredits(v)
						})
					}
				}
				renderSources()
				a.localSourceAction(detail)
				playIndex := func(index int) { a.openPlayback(*detail, index, 0) }
				if episodes != nil {
					v := episodes
					a.detailEpisodeGrid(detail, v, resume)
					ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() { a.correctionButton(detail, v) })
				} else {
					a.episodeGrid(detail, -1, playIndex)
				}
				if desc := plainDescription(detail.Desc); desc != "" && a.mobileConfig == nil {
					ui.Column().Style(sectionStyle).Children(func() {
						ui.Text("简介").Style(titleStyle)
						ui.Text(desc)
					})
				}
				a.detailExtras(detail, info)
			})
		})
	})
}

func (a *app) episodeGrid(detail *searchResult, current int, open func(int)) {
	if a.mobileConfig != nil && len(detail.Episodes) > 0 {
		episodeOrder(detail, current, open, false)
		return
	}
	desktopEpisodes(detail, current, open)
}
func desktopEpisodes(detail *searchResult, current int, open func(int)) {
	ui.Textf("选集 · %d 集", len(detail.Episodes)).Style(titleStyle)
	if len(detail.Episodes) == 0 {
		ui.Text("暂无可播放剧集").Style(mutedStyle)
		return
	}
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for index := range detail.Episodes {
			ui.Button(episodeLabel(detail, index)).Style(touchStyle, s.MaxWidth(s.Fill)).
				Disabled(index == current).OnClick(func() { open(index) })
		}
	})
}

// playPage 取一次 fresh 分集（/api/source-detail），再交给平台播放器。
func (a *app) playPage(route *ui.Route) {
	id, source := route.Param("id"), route.Param("source")
	index := atoi(route.Param("index"))
	position, _ := strconv.ParseInt(route.Query("position"), 10, 64)
	layout := a.playPageStyle()
	if runtime.GOOS == "android" {
		ui.Column().Style(pageStyle, s.Of(s.Padding(0), s.Gap(0))).Children(func() {
			a.androidPlaybackWhileVisible(route.Path(), func() {
				douban, _ := strconv.ParseInt(route.Query("douban"), 10, 64)
				item := searchResult{Source: source, ID: id, Title: route.Query("title"), Year: route.Query("year"), DoubanID: douban, short: route.Query("short") == "1"}
				item.routeEpisode = route.Query("episodeLabel")
				item.routeEpisodeSlot = index + 1
				item.historyRoute = route.Query("history") == "1" && !item.short && numberedEpisode(item.routeEpisode) != ""
				a.androidPlayPage(item, index, position, route.Query("manualSource") == "1", route.Param("index") == "")
			})
		})
		return
	}
	ui.Column().Style(pageStyle, layout).Children(func() {
		ui.Show(func() bool { return !a.fullscreen.Get() }, a.backButton)
		a.loadDetailForEpisode(source, id, true, index, "正在获取播放地址…", func(detail *searchResult) {
			a.playBody(detail, index, position, "", nil, nil)
		})
	})
}

func (chrome androidPlayback) rememberProgress(last int64, current videoState) int64 {
	// A durationless completion can advance the playlist, but it does
	// not tell us where to resume if the viewer stays on this episode.
	if !current.Ready || current.Live || current.Ended && current.DurationMS <= 0 {
		return last
	}
	if chrome.quality != nil {
		chrome.quality.remember(current.PositionMS)
	}
	return max(0, current.PositionMS/1000)
}

func (a *app) playBody(detail *searchResult, index int, position int64, media string,
	recovery *androidRecoveryHooks, observe func(videoState) bool) {
	if index < 0 || index >= len(detail.Episodes) {
		if runtime.GOOS == "android" {
			a.androidPlaybackLoadingHeader(nil)
		}
		ui.Text("该分集已不可用").Style(dangerStyle)
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			a.episodeGrid(detail, -1, func(target int) {
				a.router.Replace(playResultPath(*detail, target, 0))
			})
		})
		return
	}
	client := a.api
	if runtime.GOOS != "android" {
		ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
			ui.Text(detail.Title).Style(titleStyle)
			ui.Text(episodeLabel(detail, index) + " · " + searchSource(*detail)).Style(mutedStyle)
		})
	}
	lastPosition := max(0, position)
	clock := progressClock{local: lastPosition * 1000, remote: lastPosition * 1000}
	picking := ui.NewSignal(false)
	if recovery != nil && recovery.picking != nil {
		picking = recovery.picking
	}
	chrome := androidPlayback{title: detail.Title, episode: episodeLabel(detail, index), picking: picking, recovery: recovery}
	if runtime.GOOS == "android" {
		chrome.episode = androidWatchEpisode(detail, index)
	}
	prefs := applyVideoSkip(a.store.loadSettings(), detail.skip)
	if detail.short {
		prefs.AutoNext = true
		prefs.IntroSeconds = 0
		prefs.OutroSeconds = 0
	}
	var episodes *phoneEpisodeView
	if runtime.GOOS == "android" && detail.Source != "directplay" {
		episodes = a.phoneEpisodes(detail, index, true)
	}
	nextIndex := func() int {
		if episodes == nil {
			return index + 1
		}
		return episodes.next(index, len(detail.Episodes), episodes.hidden.Peek())
	}
	hasNext := episodes.next(index, len(detail.Episodes), nil) < len(detail.Episodes)
	if episodes != nil && prefs.NextEpisodePreCache && !client.scope.special(detail.Source) && hasNext {
		chrome.buffer = &episodeBuffer{view: ui.Current(), current: *detail, target: -1, client: client, staged: ui.NewSignal[*preparedEpisode](nil)}
		chrome.buffer.watchNetwork(a.preloadWifi)
		// Initialize once per episode. Changing picture quality remounts
		// the player but must not undo a more recent edit in the skip panel.
		if recovery != nil && recovery.skip != nil {
			recovery.onSkipReady(func(config *skipConfig) {
				chrome.buffer.current.skip = config
			})
		}
		ui.Watch(func() int { return chrome.buffer.preloadTarget(index, episodes) }, func(target, _ int) {
			chrome.buffer.retargetTo(index, target)
		})
	}
	selectEpisode := func(target int) {
		if target < 0 || target >= len(detail.Episodes) {
			return
		}
		position := episodes.resume(target)
		if position == 0 {
			chrome.buffer.handoff(a, target)
		}
		picking.Set(false)
		a.router.Replace(playResultPath(*detail, target, position))
	}
	next := func() { selectEpisode(nextIndex()) }
	advanced := false
	page, closePage := context.WithCancel(context.Background())
	ui.OnCleanup(closePage)
	sources := ui.NewSignalFunc([]searchResult(nil), nil)
	sourceStatus := ui.NewSignal("")
	searching := ui.NewSignal(false)
	searched := false
	var cancelSources context.CancelFunc
	if recovery != nil {
		stop := func() {
			if cancelSources != nil {
				cancelSources()
				cancelSources = nil
				searching.Set(false)
			}
		}
		ui.OnCleanup(mygo.App.OnDidResignActive(stop))
		ui.Watch(picking.Get, func(open, previous bool) {
			if !open && previous {
				stop()
			}
		})
	}
	findSources := func() {
		if searching.Peek() {
			return
		}
		if recovery != nil {
			recovery.quiet()
		}
		searching.Set(true)
		sourceStatus.Set("正在查找可换片源…")
		if recovery != nil {
			cancelSources = recovery.manual.lookupManual(*detail, index, searched, func(result manualResult) {
				searched = result.done && result.err == nil
				sources.Set(result.rows)
				sourceStatus.Set(result.status())
				searching.Set(!result.done)
			})
			return
		}
		ctx, cancel := context.WithTimeout(page, 15*time.Second)
		cancelSources = cancel
		a.runRequest(ctx, cancel, func(ctx context.Context, client *apiClient) func() {
			items, err := client.searchScoped(ctx, detail.Title, client.scope.special(detail.Source))
			return func() {
				searching.Set(false)
				if err != nil {
					if runtime.GOOS == "android" {
						sourceStatus.Set("查找片源失败，请重试。")
					} else {
						sourceStatus.Set("查找片源失败 · " + humanError(err))
					}
					return
				}
				searched = true
				matches := playbackSources(*detail, index, items)
				sources.Set(matches)
				if len(matches) == 0 {
					sourceStatus.Set("暂无包含当前分集的其他片源")
				} else {
					sourceStatus.Set("")
				}
			}
		})
	}
	openPicker := func() {
		picking.Set(true)
		if !searched {
			findSources()
		}
	}
	save := func(current videoState) {
		if current.Ready && !current.Live && current.Ended && current.DurationMS > 0 {
			current.PositionMS = current.DurationMS
		}
		if observe != nil && !observe(current) {
			return
		}
		lastPosition = chrome.rememberProgress(lastPosition, current)
		if saveNow, upload := clock.due(current); saveNow {
			a.saveProgress(client, detail, index, current, upload)
		}
		if current.Ended && !current.Live && prefs.AutoNext && !advanced && nextIndex() < len(detail.Episodes) {
			advanced = true
			a.win.Update(func() {
				if page.Err() == nil {
					next()
				}
			})
		}
	}
	if media == "" {
		media = client.vodURL(detail, index)
	}
	chooseSource := func(item searchResult) {
		picking.Set(false)
		item.short = detail.short
		// advanced clears started only after the playback clock moved.
		if recovery != nil && recovery.started == nil && !prefs.DisableAutoSource {
			client.rememberSwitch(*detail, item, index)
		}
		target := index
		if recovery != nil {
			target = sourceEpisodeIndex(*detail, item, index)
		}
		if target >= 0 {
			a.router.Replace(manualSourcePath(item, target, recovery.switchPosition(lastPosition)))
		}
	}
	if runtime.GOOS == "android" {
		if detail.Source == "directplay" {
			a.playVideoWithSettings(media, position, prefs, false, nil, chrome, save)
			return
		}
		pickerTab := ui.NewSignal(len(detail.Episodes) <= 1)
		if episodes.requestNames != nil {
			ui.Watch(func() bool { return picking.Get() && !pickerTab.Get() }, func(visible, _ bool) {
				if visible {
					episodes.requestNames.Set(true)
				}
			})
		}
		choice := androidWatchChoices{episodes: episodes, sources: sources, status: sourceStatus, searching: searching, findSources: findSources, selectEpisode: selectEpisode, chooseSource: chooseSource}
		if recovery != nil && !detail.short && !client.scope.special(detail.Source) {
			choice.autoSwitch = recovery.manual
		}
		openChoices := func(showSources bool) {
			pickerTab.Set(showSources)
			picking.Set(true)
			if showSources && !searched {
				findSources()
			}
		}
		chrome.openFailureSources = func() { openChoices(true) }
		if hasNext {
			chrome.nextEpisode = next
			chrome.canAdvance = func() bool {
				return episodes.next(index, len(detail.Episodes), episodes.hidden.Get()) < len(detail.Episodes)
			}
		}
		chrome.short = detail.short && !prefs.NoVertical
		chrome.quick = prefs.quickSeconds()
		if chrome.short {
			chrome.swipe = shortSwipe(index, len(detail.Episodes), selectEpisode)
		} else {
			chrome.cinema = &cinemaActions{
				more:    ui.NewSignal(false),
				sources: func() { openChoices(true) },
			}
			if len(detail.Episodes) > 1 {
				chrome.cinema.episodes = func() { openChoices(false) }
			}
		}
		chrome.commentStyle = ui.NewSignal(prefs.Comments.normalized())
		chrome.subtitleDelay = ui.NewSignal(int64(0))
		if recovery != nil {
			chrome.render = newPhoneRender(chrome.subtitleDelay, a.store, prefs)
		}
		chrome.subtitles = ui.NewSignalFunc([]subtitleCue(nil), nil)
		chrome.comments = ui.NewSignalFunc([]timedComment(nil), nil)
		track := &commentTrack{visible: chrome.comments, raw: ui.NewSignalFunc([]timedComment(nil), nil), autoLoading: ui.NewSignal(false)}
		if recovery != nil && !detail.short && !client.scope.special(detail.Source) && prefs.autoComments(a.mobileConfig.Peek()) {
			recovery.afterAdvance = func() {
				if page.Err() != nil || client != a.api || !track.beginAuto() {
					return
				}
				ctx, cancel := context.WithTimeout(page, 25*time.Second)
				item := *detail
				a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
					items, err := c.comments(ctx, commentMatchName(&item, index))
					return func() {
						track.autoLoading.Set(false)
						if err == nil && chrome.comments.Peek() == nil {
							track.load(items)
						}
					}
				})
			}
		}
		selected := ui.NewSignal(media)
		castTarget := newCastTarget()
		// Keep pause intent across player replacements within this episode.
		chrome.quality = &episodeQuality{play: ui.NewSignal(true)}
		ui.Dynamic(func() {
			url := selected.Get()
			a.playVideoWithSettings(url, lastPosition, prefs, false, func() { openChoices(len(detail.Episodes) <= 1) }, chrome, save)
		})
		tools := func() {
			qualities := detail.qualities[index]
			if len(qualities) == 0 {
				a.hlsPicker(media, selected)
			}
			if len(qualities) > 0 {
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					ui.Text("画质")
					for _, q := range qualities {
						copyDetail := *detail
						copyDetail.Episodes = []string{q.URL}
						copyDetail.PlaybackURLs = nil
						target := client.vodURL(&copyDetail, 0)
						if platformMediaURLProblem(target, client.base) == "" {
							ui.Button(q.Name).Style(touchStyle).Disabled(func() bool { return selected.Get() == target }).OnClick(func() { selected.Set(target) })
						}
					}
				})
			}
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				a.correctionButton(detail, choice.episodes)
				a.commentButton(detail, index, track)
				a.commentSettings(detail, chrome.commentStyle, track)
				a.phoneDownloadButton(*detail, index, false)
				a.phoneDownloadButton(*detail, index, true)
				a.projectionTools(chrome.subtitles, chrome.subtitleDelay, chrome.render, detail, index)
				a.castTools(selected, detail.Title, castTarget)
				a.audioButton()
				chrome.render.controls()
				a.videoEnhancement(selected)
				if c := a.mobileConfig.Peek(); !detail.short && c.StorageType != "" && c.StorageType != "localstorage" {
					if recovery != nil && recovery.skip != nil {
						ui.Show(func() bool { return recovery.skip.Get().ready }, func() {
							a.skipPanel(detail, applyVideoSkip(prefs, recovery.skip.Peek().config), chrome.buffer)
						})
					} else {
						a.skipPanel(detail, prefs, chrome.buffer)
					}
				}
			})
		}
		if chrome.short {
			a.shortControls(detail, index, choice, openChoices, tools)
		} else {
			favorite := a.favoriteControl(detail, true)
			data := a.watchData(detail, recovery)
			ui.Show(func() bool { return !picking.Get() && !a.fullscreen.Get() && !a.pipVisible() }, func() {
				a.watchInfo(detail, index, choice, func() { openChoices(false) }, favorite, data)
			})
			a.cinemaTools(detail, index, prefs.Gestures, chrome.cinema.more, tools, favorite)
		}
		a.androidWatchPicker(detail, index, picking, pickerTab, choice)
		return
	}
	a.playVideoWithSettings(media, position, prefs, false, openPicker, chrome, save)
	castTarget := newCastTarget()
	ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			if index > 0 {
				ui.Button("上一集").Style(touchStyle).OnClick(func() { a.router.Replace(playPath(detail.Source, detail.ID, index-1, 0)) })
			}
			if index+1 < len(detail.Episodes) {
				ui.Button("下一集").Style(touchStyle).OnClick(next)
			}
			ui.PrimaryButton("选集 / 换源").Style(touchStyle).OnClick(openPicker)
			if runtime.GOOS == "windows" {
				a.castTools(ui.NewSignal(media), detail.Title, castTarget)
				a.externalPlayers(media, detail.Title)
			}
		})
	})
	ui.Dialog(picking, func(panel ui.Element) {
		panel.Children(func() {
			ui.Button("关闭").Style(touchStyle, s.AlignSelf(s.End)).OnClick(func() { picking.Set(false) })
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(340)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Text("选集").Style(s.FontWeight(s.Bold))
					a.episodeGrid(detail, index, selectEpisode)
					ui.Text("换源").Style(s.FontWeight(s.Bold))
					ui.Show(func() bool { return sourceStatus.Get() != "" }, func() {
						ui.Text(sourceStatus).Style(mutedStyle)
						ui.Show(func() bool { return !searching.Get() }, func() {
							ui.Button("重新查找").Style(touchStyle).OnClick(findSources)
						})
					})
					ui.Dynamic(func() {
						items := sources.Get()
						ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
							for _, item := range items {
								ui.Button(searchSource(item)).Style(touchStyle).OnClick(func() { chooseSource(item) })
							}
						})
					})
				})
			})
		})
	})
}

func playbackSources(detail searchResult, index int, items []searchResult) []searchResult {
	// Match the same title and year to avoid carrying progress into a remake.
	if index < 0 || detail.Year == "" || detail.Year == "unknown" {
		return nil
	}
	var matches []searchResult
	seen := make(map[string]bool)
	for _, item := range items {
		key := detailPath(item.Source, item.ID)
		if item.Source == "" || item.Source == detail.Source || item.ID == "" || seen[key] ||
			item.Title != detail.Title || item.Year != detail.Year ||
			!hasPlaybackEpisode(item, index) {
			continue
		}
		seen[key] = true
		matches = append(matches, item)
	}
	return matches
}

func (a *app) playVideo(episode string, live bool, title string) {
	prefs := a.store.loadSettings()
	prefs.IntroSeconds, prefs.OutroSeconds = 0, 0
	chrome := androidPlayback{title: title}
	if live && runtime.GOOS == "android" {
		chrome.render = newPhoneRender(ui.NewSignal(int64(0)), a.store, prefs)
	}
	a.playVideoWithSettings(episode, 0, prefs, live, nil, chrome, func(videoState) {})
	if chrome.render != nil {
		chrome.render.liveMenu(a.fullscreen)
	}
}

func (a *app) saveProgress(client *apiClient, detail *searchResult, index int, current videoState, upload bool) {
	if a.episodeHistory != nil && supplementalEpisode(detail, index) {
		return
	}
	record := playRecord{
		EpisodeLabel:  historyEpisodeLabel(detail, index),
		Title:         detail.Title,
		SourceName:    detail.SourceName,
		Cover:         detail.Poster,
		Year:          detail.Year,
		Index:         index + 1, // 与网页一致用 1 基索引（src/app/play/page.tsx:6619）
		TotalEpisodes: len(detail.Episodes),
		PlayTime:      float64(current.PositionMS) / 1000,
		TotalTime:     float64(current.DurationMS) / 1000,
		SaveTime:      time.Now().UnixMilli(),
		SearchTitle:   detail.Title,
	}

	if detail.short {
		record.IsShort = true
	}
	source, id := detail.Source, detail.ID
	history := a.episodeHistory
	var key string
	var revision uint64
	if history != nil && a.api == client && !client.scope.special(source) {
		key = progressStorageKey(detail, index)
		history.persist(history.record(detail, record, true))
		revision = history.revision
	}
	if !upload {
		return
	}
	write := client.queueHistoryMutation(func() error {
		if client.currentToken() == "" {
			return errSessionExpired
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return client.savePlayRecord(ctx, source, id, record)
	})
	go func() {
		err := write()
		if err != nil {
			log.Print("保存播放进度失败")
			if key == "" {
				return
			}
		}
		a.win.Update(func() {
			if a.api == client {
				if err == nil && key != "" && a.episodeHistory == history {
					history.confirm(key, index, revision)
				}
				a.historyRevision.Set(a.historyRevision.Get() + 1)
			}
		})
	}()
}

func (a *app) signIn() {
	if a.busy.Get() {
		return
	}
	base, err := normalizeSiteURL(a.siteURL.Get())
	if err != nil {
		a.notice.Set(err.Error())
		return
	}
	if strings.HasPrefix(base, "http://") && a.confirmedPlain != base {
		a.confirmedPlain = base
		a.notice.Set("此局域网站点使用明文 HTTP，密码和会话可被同网设备读取。再次点登录确认。")
		return
	}
	a.confirmedPlain = ""

	a.siteURL.Set(base)
	a.notice.Set("")
	a.busy.Set(true)

	username := strings.TrimSpace(a.username.Get())
	password := a.password.Get()

	go func() {
		client := newAPIClient(base, "")
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		_, configErr := client.do(ctx, http.MethodGet, "/api/server-config", nil)
		var result loginResult
		loginErr := configErr
		if loginErr == nil {
			result, loginErr = client.login(ctx, username, password)
		}

		a.win.Update(func() {
			a.busy.Set(false)
			if loginErr != nil {
				a.notice.Set(humanError(loginErr))
				return
			}
			a.finishLogin(base, username, result)
		})
	}()
}
func (a *app) finishLogin(base, username string, result loginResult) {
	if !result.OK || result.Token == "" {
		a.notice.Set("站点没有返回客户端会话")
		return
	}
	if result.Auth.Username != "" {
		username = result.Auth.Username
		a.username.Set(username)
	}
	if err := a.saveAccountSettings(base, username, a.query.Get()); err != nil {
		log.Printf("保存站点设置失败：%v", err)
	} else if err := a.store.saveToken(result.Token); err != nil {
		// 存不下来不拦本次会话：token 仍在内存里，下次启动需要重新登录。
		log.Printf("保存登录会话失败（本次会话仍可用）：%v", err)
	}
	a.api = newAPIClient(base, result.Token)
	a.bindSession(a.api)
	a.password.Set("")
	a.signedIn.Set(true)
	a.notice.Set("")
}

func (a *app) signOut() {
	// Revoke only the captured Android session. Never retry with a new login.
	if runtime.GOOS == "android" && a.api.currentToken() != "" {
		session := newAPIClient(a.api.base, a.api.currentToken())
		stopInboxJob()
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
			defer cancel()
			_, _ = session.doOnce(ctx, "POST", "/api/logout", nil)
		}()
	}
	a.prepared.release()
	a.prepared = nil
	if a.cancelSearch != nil {
		a.cancelSearch()
		a.cancelSearch = nil
	}
	a.resultsClient = nil
	a.api.setToken("")
	if err := a.store.clearToken(); err != nil {
		log.Printf("清除登录会话失败：%v", err)
	}
	a.api = newAPIClient(a.siteURL.Get(), "")
	a.router = ui.NewRouter("/")
	a.signedIn.Set(false)
	a.query.Set("")
	a.submittedQuery.Set("")
	a.clearResultLists()
	a.searched.Set(false)
	a.busy.Set(false)
	a.notice.Set("")
}

func (a *app) searchNow() {
	a.searchNowWithRefresh(false)
}

func (a *app) clearResultLists() {
	a.results.Set(nil)
	if a.builtinResults != nil {
		a.builtinResults.Set(nil)
	}
}

func (a *app) searchNowWithRefresh(refresh bool) {
	query := normalizeSearchQuery(a.query.Get())
	if query == "" {
		a.notice.Set("请输入片名")
		return
	}
	if a.query.Get() != query {
		a.query.Set(query)
	}

	a.notice.Set("")
	a.searched.Set(false)
	a.submittedQuery.Set(query)
	a.busy.Set(true)
	a.clearResultLists()

	if a.cancelSearch != nil {
		a.cancelSearch()
	}
	current, stop := context.WithCancel(context.Background())
	a.cancelSearch = stop
	client := a.api
	proxy := a.store.loadSettings().VODProxy
	go func() {
		ctx, cancel := context.WithTimeout(current, 30*time.Second)
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			if client.currentToken() == "" || a.builtinResults == nil {
				return
			}
			hc := vodHTTP(proxy, false)
			defer hc.CloseIdleConnections()
			p := vodProfile{http: hc, api: client}
			p.searchBuiltins(ctx, query, func(items []searchResult) {
				a.win.Update(func() {
					if a.api == client && current.Err() == nil && a.submittedQuery.Peek() == query {
						a.builtinResults.Set(items)
					}
				})
			})
		}()
		go func() {
			historyCtx, stop := context.WithTimeout(current, 10*time.Second)
			defer stop()
			_, _ = client.do(historyCtx, http.MethodPost, "/api/searchhistory", map[string]string{"keyword": query})
		}()
		err := client.streamSearch(ctx, query, refresh, func(batch []searchResult) {
			batch = sortSearchBatchForNoOrder(batch, query)
			a.win.Update(func() {
				if a.api == client && current.Err() == nil {
					a.resultsClient = client
					a.results.Set(mergeSearchResults(a.results.Get(), batch))
				}
			})
		})

		<-done
		a.win.Update(func() {
			if a.api != client || current.Err() != nil {
				return
			}
			a.busy.Set(false)
			if err != nil {
				if a.builtinResults != nil && len(a.builtinResults.Peek()) > 0 {
					a.searched.Set(true)
				}
				a.notice.Set(humanError(err))
				return
			}
			a.searched.Set(true)
			if saveErr := a.saveAccountSettings(a.siteURL.Get(), strings.TrimSpace(a.username.Get()), query); saveErr != nil {
				log.Printf("保存最近搜索失败：%v", saveErr)
			}
		})
	}()
}

func (a *app) saveAccountSettings(site, username, query string) error {
	saved := a.store.loadSettings()
	saved.SiteURL = site
	saved.Username = username
	saved.LastQuery = query
	saved.Theme = string(a.theme.Get())
	saved.ExactSearch = a.exactSearch.Get()
	saved.AggregateSearch = a.aggregateSearch.Get()
	return a.store.saveSettings(saved)
}

func (a *app) noticeLine() {
	ui.Show(func() bool { return a.notice.Get() != "" }, func() {
		ui.Text(a.notice).Style(dangerStyle)
	})
}

func humanError(err error) string {
	if err == nil {
		return ""
	}
	switch {
	case errors.Is(err, errSiteWarning):
		return errSiteWarning.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "站点响应超时，请检查站点地址与网络"
	case errors.Is(err, errSessionExpired):
		return "登录会话已过期，请在「我的」退出后重新登录"
	case errors.Is(err, errBaseNotHTTPS), errors.Is(err, errRedirectPlain):
		// HTTPS-only 的两道防线，直接用中文原文。
		return err.Error()
	case isUnauthorized(err):
		return "站点判定未登录（401），请在「我的」退出后重新登录"
	}

	if apiErr, ok := errors.AsType[*apiError](err); ok {
		return apiErr.Error()
	}
	return "请求失败：" + truncateRunes(err.Error(), 160)
}

// 站点地址与播放直链的校验在 urlcheck.go（HTTPS-only，纯函数，带用例）。

func episodeLabel(detail *searchResult, index int) string {
	if index >= 0 && index < len(detail.EpisodeTitles) {
		if title := strings.TrimSpace(detail.EpisodeTitles[index]); title != "" {
			return title
		}
	}
	return fmt.Sprintf("第 %d 集", index+1)
}

func atoi(raw string) int {
	value := 0
	for _, char := range strings.TrimSpace(raw) {
		if char < '0' || char > '9' {
			return -1
		}
		value = value*10 + int(char-'0')
		if value > 1000000 {
			return -1
		}
	}
	return value
}

func absMilliseconds(value int64) int64 {
	if value < 0 {
		return -value
	}
	return value
}

// clock 把毫秒格式化成 mm:ss 或 h:mm:ss。
func clock(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	total := ms / 1000
	hours := total / 3600
	minutes := (total % 3600) / 60
	seconds := total % 60
	if hours > 0 {
		return fmt.Sprintf("%d:%02d:%02d", hours, minutes, seconds)
	}
	return fmt.Sprintf("%02d:%02d", minutes, seconds)
}

func (a *app) phoneSettings() {
	ui.Text("设置").Role(ui.RoleHeading).Level(2).Style(titleStyle)
	for _, group := range []struct {
		label string
		draw  func()
	}{
		{"外观", a.appearanceOptions},
		{"通用设置", a.phoneDisplaySettings},
		{"首页与云同步", a.syncPreferences},
		{"播放设置", func() { a.playbackOptions(true) }},
		{"片源与订阅", a.vodSettings},
	} {
		open := ui.NewSignal(group.label == "外观")
		ui.Column().Style(sectionStyle).Children(func() {
			ui.ButtonBase().Label(group.label).Style(s.Width(s.Fill), s.MinHeight(40), s.Justify(s.Center)).OnClick(func() { open.Set(!open.Peek()) }).Children(func() {
				ui.Row().Style(rowStyle).Children(func() {
					ui.Text(group.label).Style(equalCellStyle, s.FontWeight(s.Bold), s.FontSize(16))
					ui.Icon(func() *ui.SVG {
						if open.Get() {
							return settingsChevronUp
						}
						return settingsChevronDown
					}).Style(s.Width(18), s.Height(18), mutedStyle)
				})
			})
			ui.Show(open, group.draw)
		})
	}
	if a.update.release != nil && previewLANHTTP != "1" {
		ui.Show(func() bool { return a.router.Path() == "/settings" }, func() {
			ui.Column().Style(sectionStyle).Children(func() { ui.Text("应用更新").Style(titleStyle); a.releaseUpdateControls() })
		})
	}
	a.specialSettings()
}

var settingsChevronUp = playbackIcon("M6 15l6-6 6 6")
var settingsChevronDown = playbackIcon("M6 9l6 6 6-6")

func (a *app) preferences() {
	ui.Text("外观").Style(titleStyle)
	a.appearanceOptions()
	a.playbackPreferences()
}
func (a *app) appearanceOptions() {
	ui.Text("深色模式").Style(mutedStyle)
}

func (a *app) playPageStyle() s.Attr {
	return s.Dynamic(func() s.Attr {
		if a.fullscreen.Get() {
			return s.Of(s.Padding(0), s.Gap(0), s.Background(s.Hex("#000000")))
		}
		return s.Of(s.Padding(16), s.Gap(12))
	})
}
