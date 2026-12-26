package main

import (
	"context"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const commentFilterPath = "/api/danmaku-filter"

type commentConfig struct {
	Rules []commentRule `json:"rules"`
}
type commentBatch struct {
	items []timedComment
	rules []commentRule
}

type commentTrack struct {
	raw, visible *ui.Signal[[]timedComment]
	saved        []commentRule
	autoLoading  *ui.Signal[bool]
	manual       bool
}

// A manual request takes priority even if the sheet closes before playback
// starts. A quality change can mount a new player for this same track.
func (track *commentTrack) beginAuto() bool {
	if track.manual || track.raw.Peek() != nil || track.autoLoading.Peek() {
		return false
	}
	track.autoLoading.Set(true)
	return true
}

func (track *commentTrack) load(batch commentBatch) {
	track.raw.Set(batch.items)
	// A load started before a save may still carry the old server rules.
	if track.saved != nil {
		batch.rules = track.saved
	}
	track.apply(batch.rules)
}
func (track *commentTrack) apply(rules []commentRule) {
	track.visible.Set(filterComments(slices.Clone(track.raw.Peek()), rules))
}

func (a *app) commentRuleEditor(track *commentTrack) {
	expanded := ui.NewSignal(false)
	ui.Button("站点弹幕过滤规则").Style(touchStyle).OnClick(func() { expanded.Set(!expanded.Peek()) })
	ui.Show(expanded, func() {
		t := a.task()
		rules := ui.NewSignalFunc([]commentRule(nil), nil)
		t.feedback()
		t.busy.Set(true)
		a.load(func(ctx context.Context, c *apiClient) func() {
			config, err := requestJSON[commentConfig](ctx, c, commentFilterPath)
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set(humanError(err))
					return
				}
				rules.Set(append([]commentRule{}, config.Rules...))
			}
		})
		ui.Show(func() bool { return rules.Get() != nil }, func() {
			keyword := ui.NewSignal("")
			regex := ui.NewSignal(false)
			ui.TextInput(keyword).Placeholder("关键词或正则表达式").Style(s.Width(s.Fill), s.MinHeight(44))
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.Button(func() string {
					if regex.Get() {
						return "正则"
					}
					return "普通"
				}).Style(touchStyle).OnClick(func() { regex.Set(!regex.Peek()) })
				ui.Button("添加").Style(touchStyle).Disabled(t.busy).OnClick(func() {
					word := strings.TrimSpace(keyword.Peek())
					if word == "" {
						t.status.Set("请输入过滤内容")
						return
					}
					kind := "normal"
					if regex.Peek() {
						kind = "regex"
						if _, err := regexp.Compile(word); err != nil {
							t.status.Set("无效或不支持的正则表达式")
							return
						}
					}
					rule := commentRule{ID: strconv.FormatInt(time.Now().UnixNano(), 10), Keyword: word, Type: kind, Enabled: true}
					rules.Set(append(slices.Clone(rules.Peek()), rule))
					keyword.Set("")
					t.status.Set("尚未保存")
				})
				ui.Button("保存规则").Style(touchStyle).Disabled(t.busy).OnClick(func() {
					draft := rules.Peek()
					t.send("POST", commentFilterPath, commentConfig{Rules: draft}, "规则已保存", func() {
						track.saved = draft
						track.apply(draft)
					})
				})
			})
			ui.Dynamic(func() {
				for i, rule := range rules.Get() {
					kind := "普通"
					if rule.Type == "regex" {
						kind = "正则"
					}
					ui.Text(kind + " · " + rule.Keyword)
					ui.Row().Style(rowStyle).Children(func() {
						action := "启用"
						if rule.Enabled {
							action = "停用"
						}
						ui.Button(action).Style(touchStyle).Disabled(t.busy).OnClick(func() {
							next := slices.Clone(rules.Peek())
							next[i].Enabled = !next[i].Enabled
							rules.Set(next)
							t.status.Set("尚未保存")
						})
						ui.Button("删除").Style(touchStyle).Disabled(t.busy).OnClick(func() {
							rules.Set(slices.Delete(slices.Clone(rules.Peek()), i, i+1))
							t.status.Set("尚未保存")
						})
					})
				}
			})
		})
	})
}
