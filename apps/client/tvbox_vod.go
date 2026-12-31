package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type vodManager struct {
	following    *ui.Signal[*vodFollows]
	checking     *ui.Signal[bool]
	followStatus *ui.Signal[string]
	queue        *vodQueue
	watch        *tvbox.Store
	shelf        *ui.Signal[string]
	revision     *ui.Signal[int]
	hideContinue bool
	resumeRef    *tvbox.FavoriteEntry
	task         mobileTask
	profile      vodProfile
	state        *ui.Signal[*tvbox.State]
	selection    *ui.Signal[*vodSelection]
	searching    *ui.Signal[bool]
	report       *ui.Signal[*vodReport]
	cancel       context.CancelFunc
}

// The page owns a single operation at a time. Cancelling a batch must still
// deliver its completion to the view unless the page itself has gone away.
func (m *vodManager) run(timeout time.Duration, work func(context.Context) (func(), error)) {
	t := m.task
	if t.busy.Peek() {
		return
	}
	t.busy.Set(true)
	t.status.Set("")
	ctx, cancel := context.WithTimeout(t.ctx, timeout)
	m.cancel = cancel
	t.a.runRequest(t.ctx, cancel, func(_ context.Context, _ *apiClient) func() {
		apply, err := work(ctx)
		return func() {
			m.cancel = nil
			t.busy.Set(false)
			switch {
			case errors.Is(err, context.Canceled):
				t.status.Set("操作已取消")
			case errors.Is(err, context.DeadlineExceeded):
				t.status.Set("请求超时，请重试")
			case err != nil:
				t.status.Set(err.Error())
			case apply != nil:
				apply()
			}
		}
	})
}

func (m *vodManager) selectSub(sub tvbox.Subscription, depot string) {
	m.run(25*time.Second, func(ctx context.Context) (func(), error) {
		selected, err := m.profile.selectSub(ctx, sub, depot)
		if err != nil {
			return nil, err
		}
		state := tvbox.NewStore(m.profile.dir).LoadState()
		return func() { m.report.Set(nil); m.state.Set(&state); m.selection.Set(selected) }, nil
	})
}
func (m *vodManager) importText(text, name string) {
	m.run(4*time.Minute, func(ctx context.Context) (func(), error) {
		result, err := m.profile.importText(ctx, text, name)
		if err != nil {
			return nil, err
		}
		state := tvbox.NewStore(m.profile.dir).LoadState()
		return func() { m.state.Set(&state); m.report.Set(&result) }, nil
	})
}
func (m *vodManager) pickFile(text *ui.Signal[string]) {
	m.run(10*time.Minute, func(ctx context.Context) (func(), error) {
		files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择点播订阅文件", Filters: []mygo.FileFilter{{Name: "TVBox", Extensions: []string{"json", "txt"}}}})
		if err != nil {
			return nil, errors.New("无法打开文件选择器，请直接粘贴配置")
		}
		if len(files) != 1 {
			return nil, nil
		}
		// Only remove the Android picker's private cached copy, never the document.
		if runtime.GOOS == "android" {
			dir := filepath.Dir(files[0])
			if cache, e := mygo.App.Path(mygo.PathCache); e == nil && cache != "" && filepath.Dir(dir) == filepath.Join(cache, "picked") {
				defer os.Remove(dir)
				defer os.Remove(files[0])
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		raw, err := readVODText(files[0])
		if err != nil {
			return nil, err
		}
		return func() { text.Set(raw) }, nil
	})
}
func (m *vodManager) remove(id string) {
	m.run(10*time.Second, func(ctx context.Context) (func(), error) {
		err := m.profile.remove(ctx, id)
		st := tvbox.NewStore(m.profile.dir).LoadState()
		return func() {
			m.report.Set(nil)
			m.state.Set(&st)
			if err != nil {
				m.task.status.Set(err.Error())
				return
			}
			m.task.status.Set("已删除本机点播订阅")
		}, nil
	})
}

func (a *app) boxVOD() {
	t := a.newTask(true)
	dir := vodProfileDir(a.store, a.api.base, a.username.Peek())
	if dir == "" {
		ui.Text("本机存储不可用").Style(dangerStyle)
		return
	}
	m := &vodManager{task: t, profile: vodProfile{dir: dir, http: newCMSHTTP(), api: a.api}, state: ui.NewSignal[*tvbox.State](nil), selection: ui.NewSignal[*vodSelection](nil), report: ui.NewSignal[*vodReport](nil)}
	ui.OnCleanup(m.profile.http.CloseIdleConnections)
	m.queue = a.downloadsFor(m.profile)
	m.searching = ui.NewSignal(false)
	m.shelf = ui.NewSignal("")
	m.revision = ui.NewSignal(0)
	m.following = ui.NewSignal[*vodFollows](nil)
	m.checking = ui.NewSignal(false)
	m.followStatus = ui.NewSignal("")
	settingsStore := a.store
	ctx, cancel := context.WithCancel(t.ctx)
	a.runRequest(ctx, cancel, func(context.Context, *apiClient) func() {
		state := tvbox.NewStore(dir).LoadState()
		movies := phoneMovies(m.queue.dir)
		watch := a.vodWatch.open(dir)
		following, followErr := m.profile.follows(ctx, nil)
		hide := settingsStore.loadSettings().HideContinueWatching
		return func() {
			for _, movie := range movies {
				m.queue.saved[movie.key()] = true
			}
			m.watch = watch
			m.hideContinue = hide
			m.state.Set(&state)
			t.busy.Set(false)
			if followErr != nil {
				t.status.Set(followErr.Error())
				return
			}
			m.following.Set(following)
			m.checkFollows(false)
		}
	})
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		if runtime.GOOS != "android" {
			a.backButton()
		}
		ui.Dynamic(func() {
			selected := m.selection.Get()
			if m.shelf.Get() == vodDownloads {
				m.downloads(func() { m.shelf.Set("") })
				return
			}
			if selected != nil || m.searching.Get() || m.shelf.Get() != "" {
				m.catalog(selected)
				return
			}
			vodScroll(func() {
				t.feedback()
				ui.Show(func() bool { return t.busy.Get() && m.state.Get() != nil }, func() {
					ui.Button("取消操作").Style(touchStyle).OnClick(func() {
						if m.cancel != nil {
							m.cancel()
						}
					})
				})
				m.controls()
			})
		})
	})
}
func vodScroll(body func()) {
	ui.ScrollView().Style(scrollBodyStyle).Children(func() { ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(12)).Children(body) })
}
func (m *vodManager) controls() {
	t := m.task
	mode := ui.NewSignal("")
	editing := ui.NewSignal(tvbox.Subscription{})
	address, name, ua, text := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	start := func(kind string, sub tvbox.Subscription) {
		t.status.Set("")
		m.report.Set(nil)
		editing.Set(sub)
		address.Set(sub.URL)
		name.Set(sub.Name)
		ua.Set(sub.UserAgent)
		mode.Set(kind)
	}
	ui.Text("本机点播订阅").Style(titleStyle)
	if m.queue != nil {
		ui.Button(vodDownloads).Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); m.shelf.Set(vodDownloads) })
	}
	if m.shelf != nil {
		ui.Dynamic(func() {
			if m.state.Get() != nil {
				m.watchLinks()
				m.commentSource()
				m.backupPanel()
			}
		})
	}
	ui.Button("网盘登录与分享播放").Style(touchStyle).Disabled(t.busy).OnClick(func() { t.a.router.Push("/drive-companion") })
	ui.Text("仅在当前站点和账号下保存。使用免登录、无查询参数的公网 HTTPS 订阅。支持 CMS、T4 和 JSON 解析器。T3、JS、DRPY 需已有插件授权。请勿填写密码或令牌。").Style(mutedStyle)
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, kind := range []string{"添加订阅", "批量导入"} {
			ui.Button(kind).Style(touchStyle).Disabled(t.busy).OnClick(func() { start(kind, tvbox.Subscription{}) })
		}
	})
	ui.Dynamic(func() {
		kind := mode.Get()
		sub := editing.Get()
		if kind == "" {
			return
		}
		ui.Text(kind).Style(titleStyle)
		ui.TextInput(name).Label("订阅名称（选填）").ReadOnly(t.busy).Style(s.Width(s.Fill))
		if kind == "批量导入" {
			ui.Text("每行一个订阅链接，也可粘贴多仓 JSON、站点数组或完整配置。多仓列表会拆分导入。单份配置可用上方名称。每批最多 100 个新订阅。").Style(mutedStyle)
			ui.TextArea(text).Label("订阅链接或 TVBox 配置").ReadOnly(t.busy).Style(s.Width(s.Fill), s.Height(144))
			ui.Button("选择 JSON / TXT 文件").Style(touchStyle).Disabled(t.busy).OnClick(func() { m.pickFile(text) })
			ui.Button("开始导入").Style(primaryStyle).Disabled(t.busy).OnClick(func() { m.report.Set(nil); m.importText(text.Peek(), name.Peek()) })
		} else {
			if inlineVODName.MatchString(sub.URL) {
				ui.Text("本机导入的配置").Style(mutedStyle)
			} else {
				ui.TextInput(address).Autocorrect(false).Label("订阅地址").Placeholder("https://example.org/tv.json").ReadOnly(t.busy).Style(s.Width(s.Fill))
				ui.TextInput(ua).Autocorrect(false).Label("User-Agent（选填）").ReadOnly(t.busy).Style(s.Width(s.Fill))
			}
			ui.Button("保存并打开").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
				next := sub
				next.Name, next.URL, next.UserAgent = name.Peek(), address.Peek(), ua.Peek()
				m.selectSub(next, "")
			})
		}
		ui.Button("收起").Style(touchStyle).Disabled(t.busy).OnClick(func() { mode.Set("") })
	})
	ui.Dynamic(func() {
		if r := m.report.Get(); r != nil {
			ui.Text(r.summary()).Style(titleStyle)
			for _, failure := range r.failed {
				ui.Text(failure).Style(mutedStyle)
			}
		}
	})
	ui.Dynamic(func() {
		st := m.state.Get()
		if st == nil {
			return
		}
		if len(st.Subscriptions) == 0 {
			ui.Text("还没有点播订阅").Style(mutedStyle)
			return
		}
		ui.Text(fmt.Sprintf("已保存 %d 条", len(st.Subscriptions))).Style(mutedStyle)
		ui.Button("跨订阅搜索").Style(primaryStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); m.searching.Set(true) })
		vodRows(st.Subscriptions, func(sub tvbox.Subscription) {
			label := sub.Name
			if lib, err := publicLibrary(sub.URL, livePlaylist); err == nil && label != lib.Name {
				label += " · " + lib.Name
			}
			if sub.ID == st.ActiveSubID {
				label = "当前 · " + label
			}
			ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() { m.selectSub(sub, "") })
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.Button("编辑").Style(touchStyle).Disabled(t.busy).OnClick(func() { start("编辑订阅", sub) })
				confirmedAdminAction(t, "删除订阅", "从本机删除「"+sub.Name+"」及其导入配置？", func() { mode.Set(""); m.remove(sub.ID) })
			})
		})
	})
}

func vodRows[T any](rows []T, show func(T)) {
	limit := ui.NewSignal(30)
	ui.Dynamic(func() {
		count := min(limit.Get(), len(rows))
		for _, row := range rows[:count] {
			show(row)
		}
		if count < len(rows) {
			ui.Button("显示更多").Style(touchStyle).OnClick(func() { limit.Set(limit.Peek() + 30) })
		}
	})
}
