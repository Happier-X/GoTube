package main

import (
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type libraryAccounts struct {
	shelf *vodSearchShelf
	rows  *ui.Signal[*tvbox.State]
	dir   string
}

func newLibraryAccounts(h *vodSearchShelf) *libraryAccounts {
	if h == nil {
		return nil
	}
	m := &libraryAccounts{shelf: h, rows: ui.NewSignal[*tvbox.State](nil), dir: filepath.Dir(h.dir)}
	m.change(nil, nil)
	return m
}

// Use the shelf's existing write queue. Removal also withdraws the library
// from joint search, before any stored credentials are deleted.
func (m *libraryAccounts) change(edit func(*tvbox.Store) error, done func()) {
	var rows tvbox.State
	m.shelf.change(func(search *tvbox.Store) error {
		var err error
		if edit != nil {
			err = edit(search)
		}
		rows = libraryStore(m.dir).LoadState()
		return err
	}, func(tvbox.State) {
		m.rows.Set(&rows)
		if done != nil {
			done()
		}
	})
}
func saveLibrary(dir string, vault discoverSecrets, lib tvbox.RemoteLibrary, name string, access *libraryAccess) (tvbox.RemoteLibrary, error) {
	clean, err := cleanLibraryRef(lib)
	if err != nil || dir == "" {
		return tvbox.RemoteLibrary{}, errCMS
	}
	clean.Name = firstNonempty(truncateRunes(normalizeSearchQuery(name), 50), clean.Name)
	clean.ID = "saved-" + rand.Text()
	if access != nil {
		if access.origin != clean.BaseURL || access.kind != clean.Kind {
			return tvbox.RemoteLibrary{}, errCMS
		}
		clean.ID = "auth-" + rand.Text()
		if err := storeLibraryLogin(vault, dir, clean, access.login); err != nil {
			return tvbox.RemoteLibrary{}, errLibrarySecret
		}
	} else if privateLibrary(lib) {
		return tvbox.RemoteLibrary{}, errLibrarySecret
	}
	saved, _, err := libraryStore(dir).AddLibrary(clean)
	if err != nil && access != nil {
		_ = vault.Delete(librarySecret(dir, clean))
	}
	return saved, err
}
func removeLibrary(dir string, vault discoverSecrets, search *tvbox.Store, lib tvbox.RemoteLibrary) error {
	if dir == "" || !managedLibrary(lib) {
		return errCMS
	}
	if err := editSearchLibrary(search, lib, false); err != nil {
		return err
	}
	if privateLibrary(lib) {
		err := vault.Delete(librarySecret(dir, lib))
		if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return errLibrarySecret
		}
	}
	_, err := libraryStore(dir).RemoveLibrary(lib.ID)
	return err
}
func (m *libraryAccounts) saveCurrent(t mobileTask, p *libraryPage, page *ui.Signal[*libraryPage]) {
	if m == nil || managedLibrary(p.lib) {
		return
	}
	name := ui.NewSignal("")
	ui.TextInput(name).Placeholder("媒体库名称（可选）").Style(s.Width(s.Fill))
	if p.access != nil {
		ui.Text("保存后，账号和登录凭据只保存在本机系统安全存储中。未保存的登录在断开后失效。").Style(mutedStyle)
	}
	ui.Button("保存到我的媒体库").Style(touchStyle).Disabled(t.busy).OnClick(func() {
		label := name.Peek()
		t.busy.Set(true)
		t.status.Set("")
		var saved tvbox.RemoteLibrary
		var err error
		m.change(func(*tvbox.Store) error {
			saved, err = saveLibrary(m.dir, mygo.Secrets, p.lib, label, p.access)
			return err
		}, func() {
			t.busy.Set(false)
			if err != nil {
				t.status.Set("未能保存，请检查设备安全存储和可用空间，本次连接仍可使用")
				return
			}
			if page.Peek() == p {
				next := *p
				next.lib = saved
				page.Set(&next)
			}
			t.status.Set("已保存到我的媒体库")
		})
	})
}
func (m *libraryAccounts) list(t mobileTask, open func(libraryPage)) {
	if m == nil {
		return
	}
	m.shelf.feedback()
	ui.Dynamic(func() {
		st := m.rows.Get()
		if st == nil || len(st.Libraries) == 0 {
			return
		}
		ui.Text("我的媒体库").Style(titleStyle)
		for _, saved := range st.Libraries {
			lib, err := cleanLibraryRef(saved)
			if err != nil || !managedLibrary(lib) {
				continue
			}
			label := lib.Kind.Label()
			if privateLibrary(lib) {
				label += " · 已保存登录"
			}
			ui.Text(label + " · " + lib.BaseURL).Style(mutedStyle)
			edit := ui.NewSignal(false)
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.Button("打开 · "+lib.Name).Style(touchStyle, s.Shrink(1)).Disabled(t.busy).OnClick(func() { open(libraryPage{lib: lib, dir: "/"}) })
				if privateLibrary(lib) {
					ui.Button("更新登录").Style(touchStyle).Disabled(t.busy).OnClick(func() { edit.Set(!edit.Peek()) })
				}
				confirmedAdminAction(t, "移除媒体库", "移除「"+lib.Name+"」的地址、已保存登录和联合搜索授权？", func() {
					t.busy.Set(true)
					var err error
					m.change(func(search *tvbox.Store) error { err = removeLibrary(m.dir, mygo.Secrets, search, lib); return err }, func() {
						t.busy.Set(false)
						if err != nil {
							t.status.Set("未能完整移除，请检查系统安全存储后重试")
							return
						}
						t.status.Set("已移除媒体库")
					})
				})
			})
			ui.Show(edit, func() {
				ui.Text("重新登录成功后更新本机凭据，保留原有的联合搜索设置。").Style(mutedStyle)
				libraryLoginForm(t, []tvbox.RemoteKind{lib.Kind}, func(_ tvbox.RemoteKind, login libraryLogin) { m.renew(t, lib, login) })
			})
		}
	})
}
func renewLibraryLogin(vault discoverSecrets, dir string, lib tvbox.RemoteLibrary, login libraryLogin) error {
	for _, saved := range libraryStore(dir).LoadState().Libraries {
		if sameLibrary(saved, lib) {
			return storeLibraryLogin(vault, dir, lib, login)
		}
	}
	return errLibrarySecret
}
func (m *libraryAccounts) renew(t mobileTask, lib tvbox.RemoteLibrary, login libraryLogin) {
	t.busy.Set(true)
	t.status.Set("")
	ctx, cancel := context.WithTimeout(t.ctx, 20*time.Second)
	t.a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
		hc := newCMSHTTP()
		defer hc.CloseIdleConnections()
		page := libraryPage{lib: lib, pending: login, dir: "/"}
		_, err := page.fetch(ctx, hc, "")
		return func() {
			if err != nil || ctx.Err() != nil {
				t.busy.Set(false)
				t.status.Set("登录未通过，请核对媒体库凭据")
				return
			}
			m.change(func(*tvbox.Store) error { err = renewLibraryLogin(mygo.Secrets, m.dir, lib, login); return err }, func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set("未能更新本机登录，请检查系统安全存储")
					return
				}
				t.status.Set("媒体库登录已更新")
			})
		}
	})
}
func libraryLoginControls(t mobileTask, address *ui.Signal[string], open func(libraryPage)) {
	show := ui.NewSignal(false)
	ui.Button("登录媒体库").Style(touchStyle).Disabled(t.busy).OnClick(func() { show.Set(!show.Peek()) })
	ui.Show(show, func() {
		ui.Text("请确认上方地址属于受信任的服务。OpenList 支持账号密码或 Token，WebDAV 使用账号密码。").Style(mutedStyle)
		libraryLoginForm(t, []tvbox.RemoteKind{tvbox.RemoteOpenList, tvbox.RemoteWebDAV}, func(kind tvbox.RemoteKind, login libraryLogin) {
			lib, err := publicLibrary(address.Peek(), kind)
			if err != nil {
				t.status.Set("请填写有效的公网 HTTPS 媒体库地址")
				return
			}
			open(libraryPage{lib: lib, dir: "/", pending: login})
		})
	})
}
func libraryLoginForm(t mobileTask, kinds []tvbox.RemoteKind, submit func(tvbox.RemoteKind, libraryLogin)) {
	user, password, token := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	ui.TextInput(user).Autocorrect(false).ReadOnly(t.busy).Label("媒体库账号").Style(s.Width(s.Fill))
	ui.TextInput(password).Password(true).Autocorrect(false).ReadOnly(t.busy).Label("密码").Style(s.Width(s.Fill))
	if slices.Contains(kinds, tvbox.RemoteOpenList) {
		ui.TextInput(token).Password(true).Autocorrect(false).ReadOnly(t.busy).Label("OpenList Token").Style(s.Width(s.Fill))
	}
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, kind := range kinds {
			ui.Button("登录 " + kind.Label()).Style(touchStyle).Disabled(t.busy).OnClick(func() {
				login := libraryLogin{strings.TrimSpace(user.Peek()), password.Peek(), strings.TrimSpace(token.Peek())}
				if !login.valid(kind) {
					t.status.Set("请填写账号和密码，或只填写 OpenList Token")
					return
				}
				submit(kind, login)
			})
		}
	})
}
