package main

import (
	"context"
	"path/filepath"
	"strings"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The local TVBox profile belongs to the signed-in site and user. It is
// independent of the site-managed channels and of temporary playlist opens.
type liveShelf struct {
	dir   string
	state *ui.Signal[*tvbox.State]
}

func liveProfileDir(store sessionStore, site, user string) string {
	if d, ok := store.(*deviceStore); ok && d.dir != "" && site != "" {
		return filepath.Join(d.dir, "tvbox-live", phoneKey(site, user))
	}
	return ""
}

func (a *app) newLiveShelf(t mobileTask) liveShelf {
	shelf := liveShelf{dir: liveProfileDir(a.store, a.api.base, a.username.Peek()), state: ui.NewSignal[*tvbox.State](nil)}
	if shelf.dir != "" {
		shelf.readOrRemove(t, "")
	}
	return shelf
}

func (shelf liveShelf) readOrRemove(t mobileTask, id string) {
	ctx, cancel := context.WithCancel(t.ctx)
	t.a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
		store := tvbox.NewStore(shelf.dir)
		var st tvbox.State
		var err error
		if id != "" && ctx.Err() == nil {
			st, err = store.RemoveSubscription(id)
		} else {
			st = store.LoadState()
		}
		return func() {
			if id != "" {
				t.busy.Set(false)
			}
			if err != nil {
				t.status.Set("无法删除本机订阅")
				return
			}
			shelf.state.Set(&st)
		}
	})
}

func (p libraryPage) reloadLive(depot string) libraryPage {
	return libraryPage{lib: p.lib, dir: "/", subscription: p.subscription, depotURL: depot}
}

func savedLivePage(st *tvbox.State, sub tvbox.Subscription) (libraryPage, error) {
	lib, err := publicLibrary(sub.URL, livePlaylist)
	sub.Name = strings.TrimSpace(sub.Name)
	sub.UserAgent = strings.TrimSpace(sub.UserAgent)
	if err != nil || len(sub.UserAgent) > 512 || len(sub.Name) > 256 || strings.IndexFunc(sub.UserAgent, unicode.IsControl) >= 0 || strings.IndexFunc(sub.Name, unicode.IsControl) >= 0 {
		return libraryPage{}, errCMS
	}
	sub.URL = lib.BaseURL
	p := libraryPage{lib: lib, dir: "/", subscription: sub}
	for _, saved := range st.Subscriptions {
		if saved.ID == st.ActiveSubID && saved.URL == sub.URL {
			p.depotURL = st.ActiveDepotURL
			break
		}
	}
	return p, nil
}

// Called after validation and a successful configuration load. Prepare the
// update in memory so a failed write cannot leave two different active IDs.
func (p *libraryPage) rememberLive(dir string) (*tvbox.State, error) {
	if dir == "" || p.subscription.URL == "" || p.subscription.URL != p.lib.BaseURL || p.lib.Kind != livePlaylist {
		return nil, errCMS
	}
	disk := tvbox.NewStore(dir)
	st := disk.LoadState()
	sub := p.subscription
	if sub.ID == "" {
		draft := tvbox.NewStore("")
		if err := draft.SaveState(st); err != nil {
			return nil, err
		}
		var err error
		sub, st, err = draft.AddSubscriptionWithUA(sub.Name, sub.URL, sub.UserAgent)
		if err != nil {
			return nil, err
		}
	} else if st.ActiveSubID == sub.ID && st.ActiveDepotURL == p.depotURL {
		return &st, nil
	}
	st.ActiveSubID, st.ActiveDepotURL, st.ActiveSiteKey = sub.ID, p.depotURL, ""
	if err := disk.SaveState(st); err != nil {
		return nil, err
	}
	p.subscription = sub
	return &st, nil
}

func (shelf liveShelf) controls(t mobileTask, address *ui.Signal[string], open func(libraryPage)) {
	name, ua := ui.NewSignal(""), ui.NewSignal("")
	edit := ui.NewSignal(false)
	ui.Button("添加或更新直播订阅").Style(touchStyle).Disabled(t.busy).OnClick(func() { edit.Set(!edit.Peek()) })
	launch := func(sub tvbox.Subscription) {
		st := shelf.state.Peek()
		if st == nil {
			return
		}
		next, err := savedLivePage(st, sub)
		if err != nil {
			t.status.Set("请检查公网 HTTPS 地址、名称和 User-Agent")
			return
		}
		open(next)
	}
	ui.Show(edit, func() {
		ui.Text("使用上方地址。相同地址会更新名称和 User-Agent。仅保存在本机当前账号下，请勿填写登录信息。").Style(mutedStyle)
		ui.TextInput(name).Placeholder("订阅名称（选填）").Style(s.Width(s.Fill))
		ui.TextInput(ua).Placeholder("User-Agent（选填）").Autocorrect(false).Style(s.Width(s.Fill))
		ui.Button("保存并打开").Style(touchStyle).Disabled(func() bool { return t.busy.Get() || shelf.state.Get() == nil }).OnClick(func() {
			launch(tvbox.Subscription{Name: name.Peek(), URL: address.Peek(), UserAgent: ua.Peek()})
		})
	})
	ui.Dynamic(func() {
		st := shelf.state.Get()
		if st == nil || len(st.Subscriptions) == 0 {
			return
		}
		ui.Text("本机直播订阅").Style(titleStyle)
		limit := ui.NewSignal(20)
		ui.Dynamic(func() {
			count := min(limit.Get(), len(st.Subscriptions))
			for _, sub := range st.Subscriptions[:count] {
				label := sub.Name
				if lib, err := publicLibrary(sub.URL, livePlaylist); err == nil && label != lib.Name {
					label += " · " + lib.Name
				}
				if st.ActiveSubID == sub.ID {
					label = "当前 · " + label
				}
				ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() { launch(sub) })
				ui.Row().Style(rowStyle).Children(func() {
					ui.Button("编辑").Style(touchStyle).Disabled(t.busy).OnClick(func() {
						address.Set(sub.URL)
						name.Set(sub.Name)
						ua.Set(sub.UserAgent)
						edit.Set(true)
					})
					confirmedAdminAction(t, "删除订阅", "从本机删除「"+sub.Name+"」？", func() {
						if t.busy.Peek() {
							return
						}
						if address.Peek() == sub.URL {
							address.Set("")
							name.Set("")
							ua.Set("")
							edit.Set(false)
						}
						t.status.Set("")
						t.busy.Set(true)
						shelf.readOrRemove(t, sub.ID)
					})
				})
			}
			if count < len(st.Subscriptions) {
				ui.Button("显示更多订阅").Style(touchStyle).OnClick(func() { limit.Set(limit.Peek() + 20) })
			}
		})
	})
}
