// Adapted from MyDouyin ce63a428cf4f app/tv_player.go. See internal/mytv/NOTICE.
package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func localPlayerPath(raw string) bool {
	return filepath.IsAbs(raw) && filepath.VolumeName(raw) != "" && !strings.HasPrefix(filepath.ToSlash(raw), "//") && strings.EqualFold(filepath.Ext(raw), ".exe")
}
func configuredPlayer(p settings) (tvbox.ExternalPlayer, bool) {
	if p.VODExternal == "" || p.VODExternal == tvbox.CustomPlayerID && !localPlayerPath(p.VODPlayerPath) {
		return tvbox.ExternalPlayer{}, false
	}
	for _, player := range tvbox.DetectExternalPlayers(p.VODPlayerPath) {
		if player.ID == p.VODExternal && localPlayerPath(player.Path) {
			info, err := os.Stat(player.Path)
			return player, err == nil && info.Mode().IsRegular()
		}
	}
	return tvbox.ExternalPlayer{}, false
}
func (a *app) externalPreferences(p settings, save func(func(*settings)) bool) {
	open := ui.NewSignal(false)
	ui.Button("本机点播默认播放器").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		t := a.task()
		options := ui.NewSignalFunc([]tvbox.ExternalPlayer(nil), nil)
		label := ui.NewSignal(firstNonempty(p.VODPlayerPath, p.VODExternal, "内置播放器"))
		selectPlayer := func(player tvbox.ExternalPlayer) {
			if save(func(st *settings) {
				st.VODExternal = player.ID
				st.VODPlayerPath = ""
				if player.ID == tvbox.CustomPlayerID {
					st.VODPlayerPath = player.Path
				}
			}) {
				p.VODExternal, p.VODPlayerPath = player.ID, ""
				if player.ID == tvbox.CustomPlayerID {
					p.VODPlayerPath = player.Path
				}
				label.Set(firstNonempty(player.Path, "内置播放器"))
				options.Set(nil)
				t.status.Set("")
			}
		}
		ui.Text(func() string { return "当前默认 · " + label.Get() }).Style(mutedStyle)
		ui.Text("外部播放器将收到可直接播放的完整视频地址。仅选择可信程序。直播、需要请求头的地址及本机中继仍用内置播放器。").Style(mutedStyle)
		choose := func(custom bool) {
			path := p.VODPlayerPath
			t.busy.Set(true)
			t.status.Set("")
			ctx, cancel := context.WithCancel(t.ctx)
			a.runRequest(ctx, cancel, func(context.Context, *apiClient) func() {
				var rows []tvbox.ExternalPlayer
				if custom {
					files, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择播放器", Filters: []mygo.FileFilter{{Name: "Windows 播放器", Extensions: []string{"exe"}}}})
					if err == nil && len(files) == 1 && localPlayerPath(files[0]) {
						rows = []tvbox.ExternalPlayer{{ID: tvbox.CustomPlayerID, Path: files[0], Name: "自选播放器"}}
					}
				} else {
					rows = tvbox.DetectExternalPlayers(path)
				}
				return func() {
					t.busy.Set(false)
					options.Set(rows)
					if len(rows) == 0 && !custom {
						t.status.Set("未找到播放器，可手动选择本机 EXE")
					}
				}
			})
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Button("自动检测").Style(touchStyle).Disabled(t.busy).OnClick(func() { choose(false) })
			ui.Button("选择 EXE").Style(touchStyle).Disabled(t.busy).OnClick(func() { choose(true) })
			ui.Button("恢复内置播放器").Style(touchStyle).Disabled(t.busy).OnClick(func() { selectPlayer(tvbox.ExternalPlayer{}) })
		})
		t.feedback()
		ui.Dynamic(func() {
			for _, row := range options.Get() {
				ui.Button("设为默认 · " + row.Name + " · " + row.Path).Style(touchStyle).Disabled(t.busy).OnClick(func() { selectPlayer(row) })
			}
		})
	})
}

// The player is mounted only after the OS rejects a launch, or the viewer
// explicitly returns. An external process cannot report progress to GoTube.
func (a *app) defaultPlayer(p settings, v *libraryPlayback, back, internal func()) {
	if runtime.GOOS != "windows" || p.VODExternal == "" || v.live || len(v.headers) > 0 || !castMedia(v.media, a.api.base) {
		internal()
		return
	}
	builtin := ui.NewSignal(false)
	status := ui.NewSignal("正在打开外部播放器…")
	ctx, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	view := ui.Current()
	go func() {
		player, ok := configuredPlayer(p)
		if ctx.Err() != nil {
			return
		}
		ok = ok && tvbox.LaunchExternalPlayer(player, v.media, v.title, nil) == nil
		view.Post(func() {
			if ctx.Err() != nil {
				return
			}
			if ok {
				status.Set("已交给 " + player.Name + " 播放，外部进度不会同步")
			} else {
				status.Set("外部播放器启动失败，已切回内置播放器")
				builtin.Set(true)
			}
		})
	}()
	ui.Show(builtin, func() {
		ui.Show(func() bool { return status.Get() != "" && !a.fullscreen.Get() }, func() { ui.Text(status).Style(mutedStyle) })
		internal()
	}, func() {
		ui.Text(status).Style(mutedStyle)
		ui.Button("改用内置播放器").Style(primaryStyle).OnClick(func() { stop(); status.Set(""); builtin.Set(true) })
		ui.Button("返回").Style(touchStyle).OnClick(func() { stop(); back() })
	})
}
