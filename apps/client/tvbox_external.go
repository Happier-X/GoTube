// Adapted from MyDouyin ce63a428cf4f app/tv_player.go. See internal/mytv/NOTICE.
package main

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func localPlayerPath(raw string) bool {
	return filepath.IsAbs(raw) && filepath.VolumeName(raw) != "" && !strings.HasPrefix(filepath.ToSlash(raw), "//") && strings.EqualFold(filepath.Ext(raw), ".exe")
}

func localPlayers(path string) []tvbox.ExternalPlayer {
	if !localPlayerPath(path) {
		path = ""
	}
	var players []tvbox.ExternalPlayer
	for _, player := range tvbox.DetectExternalPlayers(path) {
		if localPlayerPath(player.Path) {
			if info, err := os.Stat(player.Path); err == nil && info.Mode().IsRegular() {
				players = append(players, player)
			}
		}
	}
	return players
}

func configuredPlayer(p settings) (tvbox.ExternalPlayer, bool) {
	if p.VODExternal == "" || p.VODExternal == tvbox.CustomPlayerID && !localPlayerPath(p.VODPlayerPath) {
		return tvbox.ExternalPlayer{}, false
	}
	for _, player := range localPlayers(p.VODPlayerPath) {
		if player.ID == p.VODExternal {
			return player, true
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
		ui.Text("仅选择可信程序。外部播放器会收到完整视频地址。需要请求头的点播只发送临时本机地址，请保持播放页打开。直播和登录媒体库仍用内置播放器。").Style(mutedStyle)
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
					rows = localPlayers(path)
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

// A loopback URL is eligible only when we create it here from a public VOD.
// Never hand an existing relay, private library or site credential to a player.
func externalVODAllowed(v *libraryPlayback, base string) bool {
	if v.live || v.private != nil || !castMedia(v.media, base) || len(mergeHeaderMaps(nil, v.headers)) != len(v.headers) {
		return false
	}
	for k, value := range v.headers {
		if strings.IndexFunc(k, unicode.IsControl) >= 0 || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

type externalLaunch func(tvbox.ExternalPlayer, string, string, map[string]string) error

// Use the same public HTTPS transport and signed HLS paths as built-in playback.
// Keep headers off the command line, including when the relay fails to open.
func launchExternalVOD(ctx context.Context, player tvbox.ExternalPlayer, v *libraryPlayback, client *http.Client, launch externalLaunch) bool {
	if ctx.Err() != nil {
		return false
	}
	target, title := v.media, v.title
	if len(v.headers) > 0 {
		var err error
		target, err = openLiveRelay(ctx, client, v.media, v.headers)
		if err != nil {
			return false
		}
		title = watchText(title)
	}
	return ctx.Err() == nil && launch(player, target, title, nil) == nil
}

func (a *app) defaultPlayer(p settings, v *libraryPlayback, back, internal func()) {
	if runtime.GOOS != "windows" || p.VODExternal == "" || !externalVODAllowed(v, a.api.base) {
		internal()
		return
	}
	a.externalHandoff(v, back, internal, func(ctx context.Context) (string, bool) {
		player, ok := configuredPlayer(p)
		if !ok {
			return "", false
		}
		var client *http.Client
		if len(v.headers) > 0 {
			client = vodHTTP(p.VODProxy, true)
		}
		return player.Name, launchExternalVOD(ctx, player, v, client, tvbox.LaunchExternalPlayer)
	})
}

// Manual handoff keeps the built-in player mounted. Pause only after a
// successful launch and keep the relay alive until replacement or cleanup.
func (a *app) externalHeaderPlayers(v *libraryPlayback, p settings, local *episodeQuality) {
	if runtime.GOOS != "windows" || local == nil || len(v.headers) == 0 || !externalVODAllowed(v, a.api.base) {
		return
	}
	a.externalPicker(local, func() []tvbox.ExternalPlayer { return localPlayers(p.VODPlayerPath) }, func(ctx context.Context, player tvbox.ExternalPlayer) bool {
		return launchExternalVOD(ctx, player, v, vodHTTP(p.VODProxy, true), tvbox.LaunchExternalPlayer)
	})
}

func (a *app) externalPicker(local *episodeQuality, detect func() []tvbox.ExternalPlayer, launch func(context.Context, tvbox.ExternalPlayer) bool) {
	t := a.task()
	view := ui.Current()
	options := ui.NewSignalFunc([]tvbox.ExternalPlayer(nil), nil)
	var release context.CancelFunc
	choose := func(player tvbox.ExternalPlayer) {
		t.busy.Set(true)
		ctx, cancel := context.WithCancel(t.ctx)
		go func() {
			ok := launch(ctx, player)
			view.Post(func() {
				if ctx.Err() != nil {
					return
				}
				t.busy.Set(false)
				if !ok {
					cancel()
					t.status.Set("外部播放器启动失败，继续使用内置播放器")
					return
				}
				if release != nil {
					release()
				}
				release = cancel
				if local.pauseLocal != nil {
					local.pauseLocal()
				} else {
					local.play.Set(false)
				}
				options.Set(nil)
				t.status.Set("已启动 " + player.Name + "，离开此页将关闭本机中继")
			})
		}()
	}
	ui.Button("外部播放器").Style(touchStyle).Disabled(t.busy).OnClick(func() {
		if len(options.Peek()) > 0 {
			options.Set(nil)
			t.status.Set("")
			return
		}
		t.busy.Set(true)
		go func() {
			players := detect()
			view.Post(func() {
				if t.ctx.Err() != nil {
					return
				}
				t.busy.Set(false)
				options.Set(players)
				if len(players) == 0 {
					t.status.Set("未检测到外部播放器")
				} else {
					t.status.Set("所选程序将收到临时本机地址，请确认程序路径")
				}
			})
		}()
	})
	t.feedback()
	ui.Dynamic(func() {
		for _, player := range options.Get() {
			ui.Button(player.Name + " · " + player.Path).Style(touchStyle).Disabled(t.busy).OnClick(func() { choose(player) })
		}
	})
}

// Mount the original player only on failure or explicit return, preserving
// its pending seek. The relay belongs to this episode, not to the process.
func (a *app) externalHandoff(v *libraryPlayback, back, internal func(), launch func(context.Context) (string, bool)) {
	builtin := ui.NewSignal(false)
	status := ui.NewSignal("正在打开外部播放器…")
	ctx, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	view := ui.Current()
	go func() {
		name, ok := launch(ctx)
		if ctx.Err() != nil {
			return
		}
		view.Post(func() {
			if ctx.Err() != nil {
				return
			}
			if ok {
				message := "已交给 " + name + " 播放，外部进度不会同步"
				if len(v.headers) > 0 {
					message += "。离开此页或改用内置播放器将关闭本机中继"
				}
				status.Set(message)
			} else {
				stop()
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
