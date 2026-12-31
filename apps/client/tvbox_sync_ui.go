package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type syncDraft struct {
	raw     []byte
	summary string
	remote  *syncDAV
	version syncDAVVersion
}

func saveSyncFile(ctx context.Context, dir string, raw []byte, save func(string, string) (string, error)) (string, error) {
	tmp, err := os.CreateTemp(dir, "tvbox-sync-*.json")
	if err != nil {
		return "", errVODWrite
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if tmp.Close() != nil || err != nil {
		return "", errVODWrite
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	dest, err := save(tmp.Name(), "gotube-tvbox.json")
	if err != nil {
		return "", errors.New("保存备份失败")
	}
	if dest == "" {
		return "已取消保存", nil
	}
	return "已导出完整备份", nil
}

func (m *vodManager) syncPanel() {
	t := m.task
	open := ui.NewSignal(false)
	ui.Button("完整备份与 WebDAV 同步").Style(touchStyle).Disabled(t.busy).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		ui.Text("明文 JSON 备份可迁移公网订阅、媒体库、播放设置、收藏和历史。内嵌配置、登录凭据与插件授权不会迁移。请只使用可信文件和私人云端目录。").Style(mutedStyle)
		preview := ui.NewSignal[*syncDraft](nil)
		file := ui.NewSignal("")
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Button("导出完整备份").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				m.run(10*time.Minute, func(ctx context.Context) (func(), error) {
					raw, err := syncSnapshot(m.profile, m.watch)
					if err != nil {
						return nil, err
					}
					msg, err := saveSyncFile(ctx, m.profile.dir, raw, mygo.Dialog.SaveCopy)
					return func() { t.status.Set(msg) }, err
				})
			})
			ui.Button("选择完整备份文件").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				preview.Set(nil)
				file.Set("")
				m.pickFile(file)
			})
			ui.Show(func() bool { return file.Get() != "" }, func() {
				ui.Button("预览文件").Style(touchStyle).Disabled(t.busy).OnClick(func() {
					raw := []byte(file.Peek())
					m.run(15*time.Second, func(context.Context) (func(), error) {
						summary, err := syncPreview(raw)
						return func() { file.Set(""); preview.Set(&syncDraft{raw: raw, summary: summary}) }, err
					})
				})
			})
		})
		ui.Dynamic(func() {
			d := preview.Get()
			if d == nil {
				m.syncDAVPanel(func(d *syncDraft) { file.Set(""); preview.Set(d) })
				return
			}
			clear := func() { preview.Set(nil) }
			if d.remote != nil {
				ui.Text("WebDAV · " + d.remote.config.Base).Style(mutedStyle)
			}
			if d.summary != "" {
				ui.Text(d.summary).Style(mutedStyle)
			}
			if d.remote != nil {
				m.syncUploadPanel(d, clear)
			}
			if len(d.raw) != 0 {
				m.syncRestorePanel(d, clear)
			}
			ui.Button("关闭预览").Style(touchStyle).Disabled(t.busy).OnClick(clear)
		})
	})
}

func (m *vodManager) syncDAVPanel(show func(*syncDraft)) {
	t := m.task
	dir := m.profile.dir
	base, user, password := ui.NewSignal(""), ui.NewSignal(""), ui.NewSignal("")
	connect := func(saved bool) {
		c := syncDAVConfig{strings.TrimSpace(base.Peek()), strings.TrimSpace(user.Peek()), password.Peek()}
		m.run(time.Minute, func(ctx context.Context) (func(), error) {
			if saved {
				var err error
				c, err = loadSyncDAV(mygo.Secrets, dir)
				if err != nil {
					return nil, err
				}
			}
			dav := newSyncDAV(c, dir)
			defer dav.client.CloseIdleConnections()
			raw, version, err := dav.get(ctx)
			if err != nil {
				return nil, err
			}
			d := &syncDraft{remote: &dav, raw: raw, version: version}
			if version.exists {
				d.summary, err = syncPreview(raw)
				if err != nil {
					return nil, err
				}
			}
			return func() { password.Set(""); show(d) }, nil
		})
	}
	ui.Text("WebDAV").Style(titleStyle)
	ui.Text("在已有目录中按当前 GoTube 站点和账号分别存放。预览只读，连接可选存入系统安全存储。").Style(mutedStyle)
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Button("用已存连接预览").Style(touchStyle).Disabled(t.busy).OnClick(func() { connect(true) })
		confirmedAdminAction(t, "移除已存连接", "仅清除当前站点和账号的本机 WebDAV 连接，保留云端文件。", func() {
			m.run(10*time.Second, func(context.Context) (func(), error) {
				if err := mygo.Secrets.Delete(syncDAVKey(dir)); err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
					return nil, errors.New("无法清除 WebDAV 连接")
				}
				return func() { t.status.Set("已清除本机 WebDAV 连接") }, nil
			})
		})
	})
	ui.TextInput(base).Autocorrect(false).Label("WebDAV 目录").Placeholder("https://dav.example.com/backup/").ReadOnly(t.busy).Style(s.Width(s.Fill), s.MinHeight(44))
	ui.TextInput(user).Autocorrect(false).Label("WebDAV 用户名").ReadOnly(t.busy).Style(s.Width(s.Fill), s.MinHeight(44))
	ui.TextInput(password).Autocorrect(false).Password(true).Label("WebDAV 密码").ReadOnly(t.busy).Style(s.Width(s.Fill), s.MinHeight(44))
	ui.Button("连接并预览云端").Style(touchStyle).Disabled(t.busy).OnClick(func() { connect(false) })
}

func (m *vodManager) syncUploadPanel(d *syncDraft, clear func()) {
	t := m.task
	ui.Button("保存此连接").Style(touchStyle).Disabled(t.busy).OnClick(func() {
		m.run(10*time.Second, func(context.Context) (func(), error) {
			err := d.remote.config.save(mygo.Secrets, d.remote.dir)
			return func() { t.status.Set("WebDAV 连接已存入系统安全存储") }, err
		})
	})
	if !d.version.writable() {
		ui.Text("服务器未返回强 ETag，仅可从云端恢复。").Style(mutedStyle)
		return
	}
	upload := func(merge bool) {
		m.run(2*time.Minute, func(ctx context.Context) (func(), error) {
			state, err := d.upload(ctx, m.profile, m.watch, merge)
			if err != nil {
				// A conflict, timeout or partial write invalidates the preview.
				msg := err.Error()
				if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
					msg = "上传已中断，请重新预览云端版本"
				}
				return func() { clear(); t.status.Set(msg) }, nil
			}
			if !merge {
				return func() { clear(); t.status.Set("已上传完整备份") }, nil
			}
			return func() { clear(); m.syncRefresh(state, "已完成双向合并同步") }, nil
		})
	}
	if !d.version.exists {
		ui.Text("当前账号尚无云端备份。").Style(mutedStyle)
		ui.Button("上传首份备份").Style(primaryStyle).Disabled(t.busy).OnClick(func() { upload(false) })
		return
	}
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		confirmedAdminAction(t, "双向合并同步", "合并本机和云端的全部备份内容，并更新两端。继续吗？", func() { upload(true) })
		confirmedAdminAction(t, "覆盖云端备份", "将用本机完整备份替换预览的云端文件。继续吗？", func() { upload(false) })
	})
}

func (m *vodManager) syncRestorePanel(d *syncDraft, clear func()) {
	t := m.task
	ui.Text("选择恢复到本机的内容").Style(titleStyle)
	ui.Text("未勾选订阅时，只恢复能匹配本机已有订阅的收藏和历史。").Style(mutedStyle)
	var choices []*ui.Signal[bool]
	for _, label := range []string{"订阅、选仓与站点", "媒体库", "跳过设置与弹幕", "收藏", "观看历史"} {
		choice := ui.NewSignal(true)
		choices = append(choices, choice)
		ui.Checkbox(choice, label).Disabled(t.busy)
	}
	confirmedAdminAction(t, "恢复所选内容", "将选中的备份内容合并到本机，其他类别保持不变。继续吗？", func() {
		mask := 0
		for i, choice := range choices {
			if choice.Peek() {
				mask |= 1 << i
			}
		}
		if mask == 0 {
			t.status.Set("请至少选择一项")
			return
		}
		m.run(30*time.Second, func(ctx context.Context) (func(), error) {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			state, err := syncRestore(m.profile, m.watch, d.raw, mask)
			return func() { clear(); m.syncRefresh(state, "已恢复所选内容") }, err
		})
	})
}

func (m *vodManager) syncRefresh(state tvbox.State, msg string) {
	m.report.Set(nil)
	m.selection.Set(nil)
	m.state.Set(&state)
	m.refreshWatch()
	m.task.status.Set(msg)
}
