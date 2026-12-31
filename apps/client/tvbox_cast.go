package main

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

// DLNA sends the URL to another device. Never forward a local relay,
// site API, site login or the headers used by GoTube's player.
func castMedia(raw, base string) bool {
	u, err := url.Parse(raw)
	site, siteErr := url.Parse(base)
	if err != nil || siteErr != nil || site.Hostname() == "" || !cmsMediaURL(raw) {
		return false
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	return !strings.EqualFold(host, strings.TrimSuffix(site.Hostname(), ".")) &&
		!privateHost(host) && !strings.HasSuffix(host, ".local") &&
		!strings.HasSuffix(host, ".localhost") && !strings.HasPrefix(u.Path, "/api/")
}

func newCastTarget() *ui.Signal[tvbox.CastDevice] {
	return ui.NewSignal(tvbox.CastDevice{})
}

func (a *app) externalPlayers(media, title string) {
	if !castMedia(media, a.api.base) {
		return
	}
	t := a.task()
	players := ui.NewSignalFunc([]tvbox.ExternalPlayer(nil), nil)
	ui.Button("外部播放器").Style(touchStyle).Disabled(t.busy).OnClick(func() {
		if len(players.Peek()) > 0 {
			players.Set(nil)
			t.status.Set("")
			return
		}
		t.busy.Set(true)
		ctx, cancel := context.WithTimeout(t.ctx, 5*time.Second)
		a.runRequest(ctx, cancel, func(context.Context, *apiClient) func() {
			options := tvbox.DetectExternalPlayers("")
			return func() {
				t.busy.Set(false)
				players.Set(options)
				if len(options) == 0 {
					t.status.Set("未检测到 PotPlayer、mpv、VLC 或 MPC-HC")
				} else {
					t.status.Set("所选程序将收到完整播放地址，请确认程序路径")
				}
			}
		})
	})
	t.feedback()
	ui.Dynamic(func() {
		for _, p := range players.Get() {
			ui.Button(p.Name + " · " + p.Path).Style(touchStyle).OnClick(func() {
				if err := tvbox.LaunchExternalPlayer(p, media, title, nil); err != nil {
					t.status.Set("无法启动播放器")
					return
				}
				t.status.Set("已启动 " + p.Name)
				players.Set(nil)
			})
		}
	})
}

func (a *app) castTools(media *ui.Signal[string], title string, target *ui.Signal[tvbox.CastDevice]) {
	t := a.task()
	devices := ui.NewSignalFunc([]tvbox.CastDevice(nil), nil)
	base := a.api.base
	ui.Button("搜索投屏设备").Style(touchStyle).Disabled(t.busy).OnClick(func() {
		if !castMedia(media.Peek(), base) {
			t.status.Set("当前线路需要代理或登录，请换用直连线路或系统投屏")
			return
		}
		devices.Set(nil)
		t.busy.Set(true)
		t.status.Set("正在查找同一网络中的 DLNA 设备")
		ctx, cancel := context.WithTimeout(t.ctx, 9*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
			list, err := tvbox.DiscoverCastDevices(ctx)
			return func() {
				t.busy.Set(false)
				if err != nil || len(list) == 0 {
					t.status.Set("未找到设备，请检查电视是否开启 DLNA 并连接同一网络")
					return
				}
				devices.Set(list)
				t.status.Set("所选设备将收到片名和完整播放地址，请只选择可信设备")
			}
		})
	})
	send := func(dev tvbox.CastDevice, stop bool) {
		raw := media.Peek()
		if !stop && !castMedia(raw, base) {
			t.status.Set("当前线路无法直连投屏")
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 12*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
			var err error
			if stop {
				err = tvbox.CastStop(ctx, dev)
			} else {
				err = tvbox.CastPlay(ctx, dev, raw, title)
			}
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set("设备未响应或不支持当前线路")
				} else if stop {
					target.Set(tvbox.CastDevice{})
					t.status.Set("已停止投屏")
				} else {
					target.Set(dev)
					devices.Set(nil)
					t.status.Set("已发送到 " + dev.Name)
				}
			}
		})
	}
	t.feedback()
	ui.Dynamic(func() {
		for _, dev := range devices.Get() {
			ui.Button("投屏到 " + dev.Name + " · " + dev.Host).Style(touchStyle).Disabled(t.busy).OnClick(func() { send(dev, false) })
		}
		if dev := target.Get(); dev.ControlURL != "" {
			ui.Button("停止投屏").Style(touchStyle).Disabled(t.busy).OnClick(func() { send(dev, true) })
		}
	})
}
