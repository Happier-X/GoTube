// Adapted from MyDouyin ce63a428cf4f tv_player.go (Apache-2.0).
package main

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (m *vodManager) skipSettings(p settings, site, id string) settings {
	if m.watch != nil && id != "" {
		rule := m.watch.GetSkipRule(site, id)
		if (rule.IntroSec > 0 || rule.OutroSec > 0) && rule.IntroSec >= 0 && rule.OutroSec >= 0 && rule.IntroSec <= 600 && rule.OutroSec <= 600 {
			p.IntroSeconds, p.OutroSeconds = int64(rule.IntroSec), int64(rule.OutroSec)
		}
	}
	return p
}
func vodSkipRule(intro, outro string) (tvbox.SkipRule, error) {
	a, err1 := strconv.Atoi(strings.TrimSpace(intro))
	b, err2 := strconv.Atoi(strings.TrimSpace(outro))
	if err1 != nil || err2 != nil || a < 0 || a > 600 || b < 0 || b > 600 {
		return tvbox.SkipRule{}, errors.New("片头和片尾请输入 0 到 600 的整数秒数")
	}
	return tvbox.SkipRule{IntroSec: a, OutroSec: b}, nil
}

type vodPlaybackSkip struct {
	retry   func()
	last    videoState
	hasNext bool
	seconds int64
}

func (v *vodPlaybackSkip) outro(fallback, duration time.Duration) time.Duration {
	if v == nil {
		return fallback
	}
	value := time.Duration(v.seconds) * time.Second
	if !v.hasNext || duration <= value+30*time.Second {
		return 0
	}
	return value
}
func (v *vodPlaybackSkip) mark(remaining bool) (string, bool) {
	s := v.last
	if !s.Ready || s.Live || s.DurationMS <= 0 || s.PositionMS < 0 || s.PositionMS > s.DurationMS {
		return "", false
	}
	ms := s.PositionMS
	if remaining {
		ms = s.DurationMS - ms
	}
	return strconv.FormatInt(ms/1000, 10), ms/1000 <= 600
}
func (m *vodManager) skipButtons(ref tvbox.FavoriteEntry, global settings, player *vodPlaybackSkip) {
	if m.watch == nil || ref.VodID == "" {
		return
	}
	t := m.task
	open := ui.NewSignal(false)
	saving := ui.NewSignal(false)
	ui.Button(func() string {
		m.revision.Get()
		p := m.skipSettings(global, ref.SiteKey, ref.VodID)
		return fmt.Sprintf("跳过片头 %d 秒 · 片尾 %d 秒", p.IntroSeconds, p.OutroSeconds)
	}).Style(touchStyle).Disabled(t.busy).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		p := m.skipSettings(global, ref.SiteKey, ref.VodID)
		intro, outro := ui.NewSignal(strconv.FormatInt(p.IntroSeconds, 10)), ui.NewSignal(strconv.FormatInt(p.OutroSeconds, 10))
		issue := ui.NewSignal("")
		ui.Text("本片所有分集共用。每项 0–600 秒，两项均为 0 时恢复全局设置。").Style(mutedStyle)
		for i, field := range []*ui.Signal[string]{intro, outro} {
			ui.TextInput(field).Label([]string{"片头秒数", "片尾秒数"}[i]).Style(s.Width(s.Fill))
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				for _, sec := range []string{"0", "30", "60", "90", "120"} {
					ui.Button(sec + " 秒").Style(touchStyle).OnClick(func() { field.Set(sec); issue.Set("") })
				}
			})
			if player != nil {
				ui.Button([]string{"以当前进度设为片头", "以剩余时间设为片尾"}[i]).Style(touchStyle).OnClick(func() {
					value, ok := player.mark(i == 1)
					if !ok {
						issue.Set("请在已知时长且标记不超过 600 秒时使用")
						return
					}
					field.Set(value)
					issue.Set("")
				})
			}
		}
		ui.Show(func() bool { return issue.Get() != "" }, func() { ui.Text(issue).Style(dangerStyle) })
		save := func(rule tvbox.SkipRule) {
			// Saving a rule during playback must not block auto-next or recovery.
			if saving.Peek() {
				return
			}
			saving.Set(true)
			t.a.runRequest(t.ctx, func() {}, func(context.Context, *apiClient) func() {
				_, err := m.watch.SetSkipRule(ref.SiteKey, ref.VodID, rule)
				return func() {
					saving.Set(false)
					if err != nil {
						issue.Set("无法保存跳过规则，请检查本机存储")
						return
					}
					if player != nil {
						player.seconds = m.skipSettings(global, ref.SiteKey, ref.VodID).OutroSeconds
					}
					m.refreshWatch()
					open.Set(false)
					t.status.Set("已更新本片跳过规则")
				}
			})
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Button("保存本片规则").Style(primaryStyle).Disabled(saving).OnClick(func() {
				rule, err := vodSkipRule(intro.Peek(), outro.Peek())
				if err != nil {
					issue.Set(err.Error())
					return
				}
				save(rule)
			})
			ui.Button("恢复全局设置").Style(touchStyle).Disabled(saving).OnClick(func() { save(tvbox.SkipRule{}) })
		})
	})
}
