package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type updateDevice struct {
	Build              int64
	Directory, Version string
}

type releaseUpdateUI struct {
	busy, auto, downloading, prompt *ui.Signal[bool]
	status, file, current           *ui.Signal[string]
	release                         *ui.Signal[releaseManifest]
	progress                        *ui.Signal[float64]
	lifetime                        context.Context
	cancel                          context.CancelFunc
	automatic                       bool
}

func newReleaseUpdateUI() releaseUpdateUI {
	return releaseUpdateUI{
		busy:        ui.NewSignal(false),
		auto:        ui.NewSignal(true),
		downloading: ui.NewSignal(false),
		prompt:      ui.NewSignal(false),
		status:      ui.NewSignal(""),
		current:     ui.NewSignal(""),
		file:        ui.NewSignal(""),
		release:     ui.NewSignal(releaseManifest{}),
		progress:    ui.NewSignal(0.0),
		lifetime:    context.Background(),
	}
}

func releaseNotes(body string) string {
	lines := []string{}
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "#* -"))
		if line == "" || releaseCode.MatchString(line) || strings.Contains(line, "sha256:") {
			continue
		}
		lines = append(lines, line)
	}
	notes := []rune(strings.Join(lines, "\n"))
	if len(notes) > 400 {
		return string(notes[:400]) + "…"
	}
	return string(notes)
}

func (a *app) startReleaseUpdates() {
	st := &a.update
	ctx, stop := context.WithCancel(context.Background())
	st.lifetime = ctx
	ui.OnCleanup(stop)
	st.auto.Set(!a.store.loadSettings().DisableAutoUpdate)
	ui.OnCleanup(ui.Current().After(2*time.Second, func() {
		if ctx.Err() == nil && !st.busy.Peek() && st.current.Peek() == "" {
			a.checkAppRelease(true)
		}
	}))
	ui.Dialog(st.prompt, func(panel ui.Element) {
		panel.Label("应用更新").Style(s.Width(s.Fill), s.MaxWidth(440), s.Padding(20), s.Gap(12), s.Radius(20), s.Background(s.Palette.Surface)).Children(func() {
			a.releasePanel(true)
		})
	})
}

func (a *app) saveAutoUpdate(enabled bool) {
	st := &a.update
	saved := a.store.loadSettings()
	saved.DisableAutoUpdate = !enabled
	if err := a.store.saveSettings(saved); err != nil {
		st.auto.Set(!enabled)
		st.status.Set("保存自动更新设置失败")
		return
	}
	st.auto.Set(enabled)
	if !enabled && st.automatic && st.cancel != nil {
		st.cancel()
	}
}

func (a *app) releaseUpdateControls() {
	st := &a.update
	ui.Switch(st.auto, "").Label("自动更新").Style(s.Width(s.Fill), s.Height(s.Auto), s.MinHeight(54), s.Reverse(true), s.Gap(10)).OnChange(func() { a.saveAutoUpdate(st.auto.Peek()) }).Children(func() {
		ui.Column().Style(equalCellStyle, s.Gap(4)).Children(func() {
			ui.Text("自动更新").Style(s.FontSize(16))
			ui.Text("启动时后台下载，完成后在此安装").Style(mutedStyle, s.FontSize(12))
		})
	})
	ui.Row().Style(rowStyle).Children(func() {
		ui.Text(func() string {
			if st.current.Get() == "" {
				return "GoTube"
			}
			return "GoTube  v" + st.current.Get()
		}).Style(equalCellStyle, mutedStyle)
		ui.Button("检查更新").Style(touchStyle).Disabled(st.busy).OnClick(func() { a.checkAppRelease(false) })
	})
	a.releasePanel(false)
}

func (a *app) releasePanel(dialog bool) {
	st := &a.update
	view := ui.Current()
	ui.Dynamic(func() {
		m := st.release.Get()
		if m.Version == "" {
			return
		}
		ready := st.file.Get() != ""
		title := "发现新版本 v" + m.Version
		if ready {
			title = "更新包已就绪 · v" + m.Version
		}
		if st.downloading.Get() {
			title = "正在下载 v" + m.Version
		}
		ui.Text(title).Style(s.FontSize(17), s.FontWeight(s.Bold))
		ui.Text(fmt.Sprintf("安装包 %.1f MB", float64(m.Size)/(1<<20))).Style(mutedStyle, s.FontSize(13))
		if st.downloading.Get() {
			ui.ProgressBar(st.progress).Label("更新下载进度").Style(s.Width(s.Fill), s.Height(5))
			ui.Button("取消下载").Style(touchStyle).OnClick(func() {
				if st.cancel != nil {
					st.cancel()
				}
			})
			return
		}
		if m.notes != "" {
			ui.Text(m.notes).Style(mutedStyle, s.FontSize(13), s.MaxLines(5))
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			if dialog {
				ui.Button("稍后再说").Style(touchStyle).OnClick(func() { st.prompt.Set(false) })
			}
			if ready {
				ui.PrimaryButton("安装更新").Style(touchStyle).Disabled(st.busy).OnClick(a.installRelease)
				if !dialog {
					ui.Button("重新下载").Style(touchStyle).Disabled(st.busy).OnClick(func() { a.beginReleaseDownload(false, true) })
				}
			} else {
				label := "下载更新"
				if dialog {
					label = "立即更新"
				}
				ui.PrimaryButton(label).Style(touchStyle).Disabled(st.busy).OnClick(func() { a.beginReleaseDownload(false, false) })
			}
		})
		if !dialog {
			ui.Button("浏览器下载正式 APK").Style(touchStyle).OnClick(func() {
				view.OpenURLThen(m.assetURL(m.apkName()), func(err error) {
					if err != nil {
						st.status.Set("无法打开下载页")
					}
				})
			})
		}
	})
	ui.Show(func() bool { return st.status.Get() != "" }, func() { ui.Text(st.status).Style(mutedStyle, s.FontSize(13)) })
}

func (a *app) checkAppRelease(startup bool) {
	st := &a.update
	if st.busy.Peek() {
		return
	}
	st.busy.Set(true)
	st.status.Set("正在检查更新…")
	ctx, stop := context.WithTimeout(st.lifetime, 65*time.Second)
	go func() {
		defer stop()
		d, err := readUpdateDevice(ctx)
		var m releaseManifest
		if err == nil {
			m, err = checkReleaseUpdate(ctx, d.Build)
		}
		path := ""
		if err == nil && m.valid() {
			path = cachedRelease(ctx, d, m)
		}
		a.win.Update(func() {
			if st.lifetime.Err() != nil {
				return
			}
			st.busy.Set(false)
			if d.Version != "" {
				st.current.Set(d.Version)
			}
			if err != nil {
				var dns *net.DNSError
				switch {
				case d.Build == 0:
					st.status.Set("无法读取正式版安装信息")
				case errors.Is(err, errUpdateStale):
					st.status.Set("更新渠道版本低于当前安装版本，请稍后重试")
				case errors.Is(err, errUpdateManifest):
					st.status.Set("暂时无法验证更新清单，请稍后重试")
				case errors.As(err, &dns):
					st.status.Set("无法解析更新地址，请检查网络或 DNS 设置")
				case errors.Is(err, context.DeadlineExceeded):
					st.status.Set("更新服务器连接超时，请切换网络后重试")
				default:
					st.status.Set("暂时无法获取版本信息，请稍后重试")
				}
				return
			}
			if st.acceptRelease(m, path, startup) {
				a.beginReleaseDownload(true, false)
			}
		})
	}()
}

func (a *app) beginReleaseDownload(automatic, reset bool) {
	st := &a.update
	m := st.release.Peek()
	if st.busy.Peek() || !m.valid() || automatic && !st.auto.Peek() {
		return
	}
	ctx, stop := context.WithCancel(st.lifetime)
	st.cancel = stop
	st.automatic = automatic
	st.busy.Set(true)
	st.progress.Set(0)
	st.status.Set("正在检查本地安装包…")
	st.downloading.Set(true)
	go func() {
		var previous int64
		var last time.Time
		status := func(label string) {
			previous, last = 0, time.Time{}
			a.win.Update(func() {
				if ctx.Err() == nil {
					st.status.Set(label)
				}
			})
		}
		path, err := downloadRelease(ctx, m, reset, status, func(host string, count int64) {
			speed := float64(0)
			now := time.Now()
			if !last.IsZero() && count > previous && now.Sub(last) > 50*time.Millisecond {
				speed = float64(count-previous) / now.Sub(last).Seconds() / (1 << 20)
			}
			previous, last = count, now
			label := fmt.Sprintf("%.1f / %.1f MB · %d%%", float64(count)/(1<<20), float64(m.Size)/(1<<20), count*100/m.Size)
			if speed > 0 {
				label += fmt.Sprintf(" · %.1f MB/s", speed)
			}
			a.win.Update(func() {
				if ctx.Err() != nil {
					return
				}
				st.progress.Set(float64(count) / float64(m.Size))
				st.status.Set(label)
			})
		})
		a.win.Update(func() {
			defer stop()
			if st.lifetime.Err() != nil {
				return
			}
			st.automatic = false
			st.cancel = nil
			st.busy.Set(false)
			st.downloading.Set(false)
			switch {
			case err == nil:
				st.file.Set(path)
				st.status.Set("安装包已校验，可在系统安装器中确认更新")
			case ctx.Err() != nil:
				st.status.Set("下载已取消，可稍后继续")
			default:
				st.status.Set(updateFailureText(err, false))
			}
		})
	}()
}

func (a *app) installRelease() {
	st := &a.update
	if st.busy.Peek() || st.file.Peek() == "" || !st.release.Peek().valid() {
		return
	}
	args := releaseInstallArgs(st.release.Peek(), st.file.Peek())
	st.busy.Set(true)
	st.status.Set("正在校验安装包…")
	go func() {
		ctx, stop := context.WithTimeout(st.lifetime, 35*time.Second)
		defer stop()
		var started bool
		err := mygo.Native(moonAndroidPlugin).Call(ctx, "releaseUpdateInstall", args, &started)
		a.win.Update(func() {
			if st.lifetime.Err() != nil {
				return
			}
			st.busy.Set(false)
			switch {
			case err != nil:
				st.file.Set("")
				st.status.Set(updateFailureText(err, true))
			case !started:
				st.status.Set("允许安装未知应用后，返回并点击安装更新")
			default:
				st.status.Set("请在系统安装器确认更新")
			}
		})
	}()
}

func updateFailureText(err error, installing bool) string {
	var diskErr *os.PathError
	switch {
	case errors.Is(err, syscall.ENOSPC):
		return "手机存储空间不足，请清理后重试"
	case errors.As(err, &diskErr):
		return "安装包读写失败，请检查手机存储空间"
	case errors.Is(err, errUpdateIntegrity), errors.Is(err, errResumeInvalid):
		return "安装包数据不完整或校验失败，请重新下载"
	}
	// Only show known diagnostics, never raw native paths or request URLs.
	for _, reason := range []string{"安装包不支持本机架构", "安装包发布证书不匹配", "安装包的包名、版本或构建号不匹配", "Android 无法读取或验证安装包", "安装包 SHA-256 校验失败"} {
		if strings.Contains(err.Error(), reason) {
			return reason
		}
	}
	if installing {
		return "无法打开安装器，请检查安装权限或用浏览器下载正式 APK"
	}
	return "下载失败，请检查网络后重试，或用浏览器下载正式 APK"
}

// acceptRelease decides whether startup may download without opening a dialog.
func (st *releaseUpdateUI) acceptRelease(m releaseManifest, path string, startup bool) bool {
	if !m.valid() {
		st.release.Set(releaseManifest{})
		st.file.Set("")
		st.status.Set("已是最新版本")
		st.prompt.Set(false)
		return false
	}
	st.release.Set(m)
	st.file.Set(path)
	st.status.Set("")
	st.prompt.Set(startup && !st.auto.Peek())
	return startup && st.auto.Peek() && path == ""
}
