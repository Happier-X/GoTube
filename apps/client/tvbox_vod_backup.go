// Adapted from MyDouyin ce63a428cf4f internal/tvbox/backup.go (Apache-2.0).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Only transfer portable VOD subscriptions. Reissue IDs so an incoming file
// cannot impersonate another local subscription or link to its watch records.
type vodBackup struct {
	state   tvbox.State
	skipped int
}

func portableVOD(st tvbox.State) vodBackup {
	var result vodBackup
	draft := tvbox.NewStore("")
	seen := map[string]bool{}
	for _, sub := range st.Subscriptions {
		u := strings.TrimSpace(sub.URL)
		if !allowedVOD(u) || seen[u] || len(sub.Name) > 256 || strings.IndexFunc(sub.Name, unicode.IsControl) >= 0 || strings.Contains(sub.Name, "://") {
			result.skipped++
			continue
		}
		seen[u] = true
		added, _, _ := draft.AddSubscription(strings.TrimSpace(sub.Name), u)
		if sub.ID != "" && sub.ID == st.ActiveSubID && result.state.ActiveSubID == "" {
			result.state.ActiveSubID = added.ID
			depot := st.ActiveDepotURL
			for _, part := range strings.Split(depot, "\n") {
				if !allowedVOD(part) {
					depot = ""
					break
				}
			}
			result.state.ActiveDepotURL = depot
			if watchID(st.ActiveSiteKey) {
				result.state.ActiveSiteKey = st.ActiveSiteKey
			}
		}
	}
	result.state.Subscriptions = draft.LoadState().Subscriptions
	return result
}
func parseVODBackup(raw string) (vodBackup, error) {
	var st tvbox.State
	if len(raw) > tvbox.BackupMaxBytes || json.Unmarshal([]byte(strings.TrimPrefix(raw, "\uFEFF")), &st) != nil || len(st.Subscriptions) == 0 {
		return vodBackup{}, errors.New("请选择 8 MiB 以内的 TVBox 订阅备份")
	}
	if len(st.Subscriptions) > 1000 {
		return vodBackup{}, errors.New("备份超过 1000 条订阅")
	}
	backup := portableVOD(st)
	if len(backup.state.Subscriptions) == 0 {
		return vodBackup{}, fmt.Errorf("已跳过 %d 条，没有可恢复的公网订阅", backup.skipped)
	}
	return backup, nil
}
func (b vodBackup) merge(local tvbox.State) tvbox.State {
	if b.state.ActiveSubID != "" {
		// An empty incoming selection must not inherit another depot or site.
		local.ActiveDepotURL, local.ActiveSiteKey = "", ""
	}
	return tvbox.MergeBackup(local, b.state)
}
func (b vodBackup) export(ctx context.Context, dir string, save func(string, string) (string, error)) (string, error) {
	data, err := tvbox.BackupState(b.state)
	if err != nil || len(data) == 0 {
		return "", fmt.Errorf("已跳过 %d 条，没有可备份的公网订阅", b.skipped)
	}
	if len(data) > tvbox.BackupMaxBytes || len(b.state.Subscriptions) > 1000 {
		return "", errors.New("备份超过 8 MiB 或 1000 条订阅")
	}
	tmp, err := os.CreateTemp(dir, "subscriptions-*.json")
	if err != nil {
		return "", errVODWrite
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(data)
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil {
		return "", errVODWrite
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	dest, err := save(tmp.Name(), tvbox.BackupName)
	if err != nil {
		return "", errors.New("保存订阅备份失败")
	}
	if dest == "" {
		return "已取消保存", nil
	}
	return fmt.Sprintf("已备份 %d 条订阅，跳过 %d 条", len(b.state.Subscriptions), b.skipped), nil
}
func (m *vodManager) backupPanel() {
	t := m.task
	expanded := ui.NewSignal(false)
	ui.Button("订阅备份与恢复").Style(touchStyle).Disabled(t.busy).OnClick(func() { expanded.Set(!expanded.Peek()) })
	ui.Show(expanded, func() {
		ui.Text("明文 JSON 包含公网订阅名称、地址和当前选仓、站点。跳过内嵌配置和不合规地址。自定义 User-Agent、登录信息、插件授权和观看记录不随文件迁移。请只使用可信文件。").Style(mutedStyle)
		raw := ui.NewSignal("")
		preview := ui.NewSignal[*vodBackup](nil)
		ui.Button("导出订阅备份").Style(touchStyle).Disabled(t.busy).OnClick(func() {
			st := *m.state.Peek()
			m.run(10*time.Minute, func(ctx context.Context) (func(), error) {
				message, err := portableVOD(st).export(ctx, m.profile.dir, mygo.Dialog.SaveCopy)
				return func() { t.status.Set(message) }, err
			})
		})
		ui.Button("选择备份文件").Style(touchStyle).Disabled(t.busy).OnClick(func() { preview.Set(nil); raw.Set(""); m.pickFile(raw) })
		ui.Dynamic(func() {
			if raw.Get() == "" {
				return
			}
			b := preview.Get()
			if b == nil {
				ui.Button("预览恢复内容").Style(touchStyle).Disabled(t.busy).OnClick(func() {
					text := raw.Peek()
					m.run(8*time.Second, func(context.Context) (func(), error) {
						incoming, err := parseVODBackup(text)
						return func() { preview.Set(&incoming) }, err
					})
				})
				return
			}
			current := *m.state.Get()
			merged := b.merge(current)
			added := len(merged.Subscriptions) - len(current.Subscriptions)
			ui.Text(fmt.Sprintf("新增 %d 条，同地址合并 %d 条，跳过 %d 条。保留本机其他订阅和已有 User-Agent，采用备份中的名称和当前选择。", added, len(b.state.Subscriptions)-added, b.skipped)).Style(mutedStyle)
			vodRows(b.state.Subscriptions, func(sub tvbox.Subscription) {
				name := sub.Name
				if sub.ID == b.state.ActiveSubID {
					name += " · 当前订阅"
				}
				ui.Text(name)
				ui.Text(sub.URL).Style(mutedStyle)
			})
			ui.Button("确认合并订阅").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
				m.run(10*time.Second, func(ctx context.Context) (func(), error) {
					err := m.profile.save(ctx, merged)
					return func() { m.report.Set(nil); m.state.Set(&merged); t.status.Set("订阅备份已合并") }, err
				})
			})
			ui.Button("放弃恢复").Style(touchStyle).Disabled(t.busy).OnClick(func() { preview.Set(nil); raw.Set("") })
		})
	})
}
