// Adapted from MyDouyin ce63a428cf4f tv_state.go (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"path/filepath"
	"slices"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep local queries and explicitly opted-in library references separate from
// subscription imports, account search history and exported backups.
type vodSearchShelf struct {
	task    mobileTask
	dir     string
	state   *ui.Signal[*tvbox.State]
	problem *ui.Signal[string]
	view    *ui.Context
}

func (a *app) newSearchShelf(t mobileTask) *vodSearchShelf {
	dir := vodProfileDir(a.store, a.api.base, a.username.Peek())
	if dir == "" {
		return nil
	}
	if a.searchShelf == nil {
		a.searchShelf = ui.NewSignal[*tvbox.State](nil)
	}
	h := &vodSearchShelf{t, filepath.Join(dir, "search"), a.searchShelf, ui.NewSignal(""), ui.Current()}
	h.change(nil, nil)
	return h
}

// Edits from different mounted pages must reach disk in tap order. A slow
// network search never holds this queue, even when the query changes rapidly.
func (h *vodSearchShelf) change(edit func(*tvbox.Store) error, then func(tvbox.State)) {
	a := h.task.a
	client, view := a.api, h.view
	prev, done := a.searchWrite, make(chan struct{})
	a.searchWrite = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		store := tvbox.NewStore(h.dir)
		var err error
		if edit != nil {
			err = edit(store)
		}
		if err != nil {
			store = tvbox.NewStore(h.dir)
		}
		st := store.LoadState()
		view.Post(func() {
			if a.api != client || a.searchShelf != h.state {
				return
			}
			h.state.Set(&st)
			if h.task.ctx.Err() != nil {
				return
			}
			if err != nil {
				h.problem.Set("本机搜索设置或历史保存失败")
			} else {
				h.problem.Set("")
			}
			if then != nil {
				then(st)
			}
		})
	}()
}

func editSearchLibrary(store *tvbox.Store, lib tvbox.RemoteLibrary, add bool) error {
	clean, err := cleanLibraryRef(lib)
	if err != nil || lib.Kind == livePlaylist {
		return errCMS
	}
	for _, saved := range store.LoadState().Libraries {
		if sameLibrary(saved, clean) {
			if !add {
				_, err = store.RemoveLibrary(saved.ID)
			}
			return err
		}
	}
	if add {
		_, _, err = store.AddLibrary(clean)
	}
	return err
}

func (h *vodSearchShelf) feedback() {
	ui.Show(func() bool { return h.problem.Get() != "" }, func() { ui.Text(h.problem).Style(dangerStyle) })
}
func (h *vodSearchShelf) libraryToggle(lib tvbox.RemoteLibrary) {
	h.feedback()
	ui.Dynamic(func() {
		st := h.state.Get()
		if st == nil {
			return
		}
		joined := slices.ContainsFunc(st.Libraries, func(l tvbox.RemoteLibrary) bool { return sameLibrary(lib, l) })
		label := "加入本机联合搜索"
		if joined {
			label = "移出本机联合搜索"
		}
		ui.Text("加入后会在本机保存地址，搜索本机订阅时会向此媒体库发送关键词。").Style(mutedStyle)
		ui.Button(label).Style(touchStyle).OnClick(func() {
			h.change(func(store *tvbox.Store) error { return editSearchLibrary(store, lib, !joined) }, nil)
		})
	})
}

func (h *vodSearchShelf) controls(search func(string)) {
	ui.Dynamic(func() {
		st := h.state.Get()
		if st == nil {
			return
		}
		for _, lib := range st.Libraries {
			ui.Row().Style(rowStyle).Children(func() {
				label := lib.Kind.Label()
				if managedLibrary(lib) {
					label += " · " + lib.Name
				}
				ui.Text(label+" · "+lib.BaseURL).Style(equalCellStyle, mutedStyle)
				ui.Button("移出联搜").Style(touchStyle).OnClick(func() {
					h.change(func(store *tvbox.Store) error { _, err := store.RemoveLibrary(lib.ID); return err }, nil)
				})
			})
		}
		if len(st.SearchHistory) == 0 {
			return
		}
		ui.Row().Style(rowStyle).Children(func() {
			ui.Text("本机搜索历史").Style(titleStyle, s.Grow(1))
			confirmedAdminAction(h.task, "清空搜索历史", "清空当前账号在本机的订阅搜索记录？", func() {
				h.change(func(store *tvbox.Store) error { _, err := store.ClearSearchHistory(); return err }, nil)
			})
		})
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			for _, q := range st.SearchHistory {
				ui.Row().Style(rowStyle, s.MaxWidth(s.Fill)).Children(func() {
					ui.Button(q).Style(touchStyle, s.Shrink(1)).OnClick(func() { search(q) })
					ui.Button("×").Label("删除搜索记录 " + q).Style(touchStyle).OnClick(func() {
						h.change(func(store *tvbox.Store) error { _, err := store.RemoveSearchHistory(q); return err }, nil)
					})
				})
			}
		})
	})
}
