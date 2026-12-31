package main

import (
	"context"
	"fmt"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type enginePanelService interface {
	status() tvbox.CompanionStatus
	run(context.Context, string, string, func(int64, int64)) (string, error)
}

func (a *app) engineControls(m *engineManager) {
	opts := mygo.OpenDialogOptions{Parent: a.win, Title: "选择本机引擎安装包", Filters: []mygo.FileFilter{{Name: "引擎安装包", Extensions: []string{"zip"}}}}
	enginePanel(m, m.custom, func() (string, error) {
		paths, err := mygo.Dialog.Open(opts)
		if err != nil || len(paths) != 1 {
			return "", err
		}
		return paths[0], nil
	})
}

func engineSummary(st tvbox.CompanionStatus) string {
	if !st.Installed {
		return "未安装"
	}
	state := "已停止"
	switch {
	case st.Running:
		state = "运行中"
	case st.JavaPath == "":
		state = "缺少 Java"
	}
	if v := firstNonempty(st.PackageVersion, st.Version); v != "" {
		state += " · " + v
	}
	return state
}

func engineInstallProgress(done, total int64) string {
	if total <= 0 {
		return fmt.Sprintf("已读取 %d MiB", done>>20)
	}
	if done >= total {
		return "正在校验和安装…"
	}
	return fmt.Sprintf("正在读取安装包 %d%%", 100*done/total)
}

func enginePanel(m enginePanelService, custom bool, pick func() (string, error)) {
	view := ui.Current()
	page, closePage := context.WithCancel(context.Background())
	ui.OnCleanup(closePage)
	open := ui.NewSignal(false)
	state := ui.NewSignal[*tvbox.CompanionStatus](nil)
	busy := ui.NewSignal(true)
	message := ui.NewSignal("正在检测引擎…")
	var cancel context.CancelFunc

	// Keep one worker per panel until it finishes, even after cancellation.
	// In particular, never start a second install while the first rolls back.
	launch := func(op string) {
		timeout := 2 * time.Minute
		switch op {
		case "install", "pick":
			timeout = 30 * time.Minute
		case "detect", "check":
			timeout = 20 * time.Second
		}
		ctx, stop := context.WithTimeout(page, timeout)
		cancel = stop
		go func() {
			defer stop()
			var source, msg, last string
			var err error
			report := func(text string) {
				if text == last {
					return
				}
				last = text
				view.Post(func() {
					if ctx.Err() == nil {
						message.Set(text)
					}
				})
			}
			if op == "detect" {
				st := m.status()
				if st.Installed {
					op = "check"
					view.Post(func() {
						if ctx.Err() == nil {
							state.Set(&st)
							message.Set("正在检查更新…")
						}
					})
				}
			}
			if op == "pick" {
				source, err = pick()
				if source != "" {
					op = "install"
					report("正在核对安装包…")
				}
			}
			if ctx.Err() == nil && err == nil && op != "detect" && op != "pick" {
				msg, err = m.run(ctx, op, source, func(done, total int64) {
					report(engineInstallProgress(done, total))
				})
			}
			st := m.status()
			switch {
			case ctx.Err() == context.Canceled && (err != nil || msg == ""):
				msg = "操作已取消"
			case ctx.Err() == context.DeadlineExceeded:
				msg = "引擎操作超时，请重试"
			case err != nil && op == "pick":
				msg = "无法选择安装包，请重试"
			case err != nil:
				msg = truncateRunes(err.Error(), 160)
			}
			view.Post(func() {
				if page.Err() == nil {
					state.Set(&st)
					busy.Set(false)
					message.Set(msg)
				}
			})
		}()
	}
	launch("detect")
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Button("本机引擎管理").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
		ui.Text(func() string {
			if st := state.Get(); st != nil {
				return engineSummary(*st)
			}
			return ""
		}).Style(mutedStyle)
		ui.Text(message).Style(mutedStyle)
	})
	ui.Show(open, func() {
		if custom {
			ui.Text("当前使用 GOTUBE_T3_DIR 指定的自管目录，请自行更新引擎。应用不会覆盖安装。").Style(mutedStyle)
		} else {
			ui.Text("仅用于已授权的插件片源。在线和本地 ZIP 安装均需联网核对官方 SHA-256。").Style(mutedStyle)
		}
		button := func(label, op, pending string) {
			ui.Button(label).Style(touchStyle).Disabled(busy).OnClick(func() {
				busy.Set(true)
				message.Set(pending)
				launch(op)
			})
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Dynamic(func() {
				st := state.Get()
				if st == nil {
					return
				}
				if st.Running {
					button("停止引擎", "stop", "正在停止…")
					button("重置爬虫", "reset", "正在重置…")
				} else if st.Installed && st.JavaPath != "" {
					button("启动引擎", "start", "正在启动…")
				}
				if !custom {
					if st.Installed {
						button("更新引擎", "install", "正在获取更新…")
					} else {
						button("一键安装", "install", "正在获取安装包…")
					}
					button("从文件安装", "pick", "请选择 ZIP 安装包")
				}
			})
			button("检查更新", "check", "正在检查更新…")
			ui.Show(busy, func() {
				ui.Button("取消操作").Style(touchStyle).OnClick(func() {
					cancel()
					message.Set("正在取消…")
				})
			})
		})
	})
}
