package main

import (
	"context"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A native result can request a new resolution or transfer one revocable
// content URI. Neither the page nor a provider supplies a callback URL.
func dispatchDriveResult(result string, current bool, play func(string), retry func(), release func(string)) {
	switch {
	case validDriveStream(result):
		if current && play != nil {
			play(result)
		} else {
			release(result)
		}
	case result == "retry" && current && retry != nil:
		retry()
	}
}

// Keep in sync with MoonDriveTarget.allows. Only these official sites may
// replace the top-level document. No custom protocols or arbitrary redirects.
var companionOrigins = map[string][]string{
	"夸克网盘":   {"pan.quark.cn", "uop.quark.cn", "su.quark.cn", "account.quark.cn"},
	"UC 网盘":  {"drive.uc.cn", "account.uc.cn"},
	"百度网盘":   {"pan.baidu.com", "passport.baidu.com", "wappass.baidu.com"},
	"115 网盘": {"115.com", "www.115.com", "passport.115.com"},
	"阿里云盘":   {"www.alipan.com", "alipan.com", "www.aliyundrive.com", "aliyundrive.com", "auth.alipan.com", "auth.aliyundrive.com"},
}

func companionHost(provider, raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || strings.ContainsRune(raw, '\\') || !slices.Contains(companionOrigins[provider], u.Host) {
		return ""
	}
	return u.Host
}
func companionHome(target driveShare) string {
	for _, home := range driveHomes {
		if home.provider != target.provider {
			continue
		}
		if home == target {
			return home.link
		}
		if share, ok := parseDriveShare(target.link); ok && target == share {
			return home.link
		}
	}
	return ""
}
func (a *app) driveLoginButton(label string, target driveShare, allowed func() bool, play func(string), confirmed func()) {
	if companionHome(target) == "" {
		return
	}
	switch runtime.GOOS {
	case "android":
		a.pairDriveAction(label, target.link, allowed, play, confirmed)
	case "windows":
		a.driveWebButton(label, target, allowed, confirmed)
	}
}
func (a *app) desktopDriveButton(target driveShare, allowed func() bool) {
	a.driveWebButton("在 GoTube 中打开"+target.provider, target, allowed, nil)
}
func (a *app) driveWebButton(label string, target driveShare, allowed func() bool, confirmed func()) {
	home := companionHome(target)
	if home == "" {
		return
	}
	client := a.api
	active := func() bool {
		return client != nil && a.api == client && client.currentToken() != "" && (allowed == nil || allowed())
	}
	open := ui.NewSignal(false)
	playing := ui.NewSignal("")
	ui.Button(label).Style(touchStyle).Disabled(func() bool { return open.Get() || playing.Get() != "" }).OnClick(func() {
		if active() {
			open.Set(true)
		}
	})
	ui.Dynamic(func() {
		if raw := playing.Get(); raw != "" {
			ui.Button("结束网盘播放").Style(touchStyle).OnClick(func() { playing.Set("") })
			a.driveDownloadPlayer(target.provider, raw)
		}
	})
	ui.Show(open, func() {
		ui.Text("可在官网扫码登录和播放分享。关闭后清除本次登录，登录信息不会交给片源。").Style(mutedStyle)
		ui.Button("关闭本次配对").Style(touchStyle).OnClick(func() { open.Set(false) })
		if a.win == nil {
			return
		}
		web, err := a.win.NewWebView(mygo.WebViewOptions{Page: mygo.PageOptions{Untrusted: true, Session: mygo.NewEphemeralSession()}})
		if err != nil {
			ui.Text("独立网盘窗口不可用，请更新 WebView2 或使用浏览器").Style(dangerStyle)
			return
		}
		status := ui.NewSignal("正在打开" + target.provider + "官方网页…")
		ui.Text(status).Style(mutedStyle)
		ui.OnCleanup(web.Destroy)
		page := web.Page()
		file := ui.NewSignal("")
		page.OnWillDownload(func(e *mygo.DownloadEvent) {
			e.PreventDefault()
			if !active() || !open.Peek() {
				return
			}
			if driveDownloadHost(target.provider, e.URL) == "" {
				file.Set("")
				status.Set("暂不支持此下载，请在官网播放或使用系统浏览器")
				return
			}
			file.Set(e.URL)
		})
		ui.Dynamic(func() {
			raw := file.Get()
			if raw == "" {
				return
			}
			t := a.task()
			ui.Text("官网提供了来自 " + driveDownloadHost(target.provider, raw) + " 的下载。可在关闭登录窗口后单独播放支持分段读取的视频。").Style(mutedStyle)
			ui.Button("用 GoTube 播放此文件").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
				if !active() || t.busy.Peek() {
					return
				}
				t.busy.Set(true)
				t.status.Set("")
				ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
				a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
					hc := newCMSHTTP()
					defer hc.CloseIdleConnections()
					ok := checkDriveDownload(ctx, hc, raw)
					return func() {
						t.busy.Set(false)
						if !active() || !open.Peek() || file.Peek() != raw {
							return
						}
						if !ok {
							t.status.Set("当前文件不能直接播放，请继续在官网观看")
							return
						}
						open.Set(false)
						playing.Set(raw)
					}
				})
			})
			ui.Button("忽略此下载").Style(touchStyle).OnClick(func() { file.Set("") })
			t.feedback()
		})
		page.SetPermissionHandler(func(mygo.PermissionRequest) bool { return false })
		page.SetWindowOpenHandler(func(mygo.WindowOpenRequest) *mygo.WindowOptions { return nil })
		page.OnWillNavigate(func(e *mygo.NavigateEvent) {
			if companionHost(target.provider, e.URL) == "" || !active() {
				e.PreventDefault()
				status.Set("已阻止离开当前网盘的跳转")
			}
		})
		page.OnDidNavigate(func(raw string) {
			file.Set("")
			if host := companionHost(target.provider, raw); host != "" {
				status.Set(target.provider + " · " + host)
			}
		})
		page.OnDidFailLoad(func(*mygo.LoadError) { status.Set("网页加载失败，可刷新或改用系统浏览器") })
		load := func(raw string) {
			if active() && page.LoadURL(raw) != nil {
				status.Set("无法打开官网，请使用系统浏览器")
			}
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Button("官网登录").Style(touchStyle).OnClick(func() { load(home) })
			if home != target.link {
				ui.Button("返回分享").Style(touchStyle).OnClick(func() { load(target.link) })
			}
			ui.Button("刷新网页").Style(touchStyle).OnClick(func() {
				if active() {
					page.Reload()
				}
			})
			if confirmed != nil {
				ui.Button("完成登录并重试").Style(primaryStyle).OnClick(func() {
					if open.Peek() && active() {
						open.Set(false)
						confirmed()
					}
				})
			}
		})
		if home == target.link {
			address := ui.NewSignal("")
			ui.TextInput(address).Password(true).Autocorrect(false).Label("本次登录中打开同一网盘的分享链接").Style(s.Width(s.Fill))
			ui.Button("打开本次分享").Style(touchStyle).OnClick(func() {
				share, ok := parseDriveShare(address.Peek())
				if !ok || share.provider != target.provider {
					status.Set("请填写当前网盘的 HTTPS 分享链接")
					return
				}
				address.Set("")
				load(share.link)
			})
		}
		ui.WebView(web).Style(s.Width(s.Fill), s.Height(510), s.Shrink(0))
		ui.Current().Post(func() {
			if open.Peek() && active() {
				load(target.link)
			}
		})
	})
}
