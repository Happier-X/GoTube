// Adapted from MyDouyin ce63a428cf4f tv_state.go and tv_ui.go (Apache-2.0).
// See internal/mytv/NOTICE.
package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type engineDialogService interface {
	CompanionStatus() tvbox.CompanionStatus
	CompanionUIEvents(context.Context, int64, int) (*tvbox.CompanionUIEventsResp, error)
	SendCompanionUIInput(context.Context, map[string]any) error
}

func runningDialogEngine(c engineDialogService) string {
	st := c.CompanionStatus()
	if _, ok := tvbox.LoopbackPort(st.BaseURL); ok && st.Running {
		return st.BaseURL
	}
	return ""
}

// Polling must not launch a JVM, keep it alive or reuse a cursor after restart.
func pollEngineDialogs(ctx context.Context, c engineDialogService, post func(string, tvbox.CompanionUIEventsResp)) {
	var base string
	var cursor int64
	for ctx.Err() == nil {
		if next := runningDialogEngine(c); next != base {
			base, cursor = next, 0
			post(base, tvbox.CompanionUIEventsResp{Reset: true})
		}
		delay := time.Second
		if base != "" {
			req, cancel := context.WithTimeout(ctx, 8*time.Second)
			resp, err := c.CompanionUIEvents(req, cursor, 5000)
			cancel()
			if ctx.Err() != nil {
				return
			}
			if runningDialogEngine(c) != base {
				continue
			}
			if err == nil && resp != nil {
				if resp.Reset || resp.Cursor > cursor {
					cursor = resp.Cursor
				}
				if resp.Reset || len(resp.Events) > 0 {
					post(base, *resp)
				}
				delay = 100 * time.Millisecond
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
	}
}

type engineDialogField struct {
	original string
	draft    *ui.Signal[string]
}

type enginePrompt struct {
	dialog     *tvbox.CompanionUIDialog
	nodes      []*tvbox.CompanionUINode
	fields     map[int]engineDialogField
	restricted bool
}

// Bound the size of a native form independently of the HTTP response size.
// A refresh of another field shouldn't erase a user's in-progress edit.
func newEnginePrompt(d *tvbox.CompanionUIDialog, prev *enginePrompt) *enginePrompt {
	p := &enginePrompt{dialog: d, fields: map[int]engineDialogField{}}
	budget := 128 - len(d.Buttons)
	if d.List != nil {
		budget -= len(d.List.Items)
	}
	sensitive := actionSensitive(d.Title + d.Message)
	hasInput := false
	var walk func(*tvbox.CompanionUINode)
	walk = func(n *tvbox.CompanionUINode) {
		if n == nil || budget < 0 {
			return
		}
		budget -= 1 + len(n.Options)
		if n.Kind == "input" || n.Kind == "text" {
			sensitive = sensitive || n.Password || actionSensitive(n.Hint+n.Text)
		}
		if n.Kind == "input" && n.Enabled {
			hasInput = true
			_, duplicate := p.fields[n.ID]
			if duplicate || len(p.fields) >= 12 || actionText(n.Text) != n.Text {
				sensitive = true
			} else {
				v := engineDialogField{n.Text, ui.NewSignal(n.Text)}
				if prev != nil {
					if old, ok := prev.fields[n.ID]; ok && old.original == n.Text {
						v = old
					}
				}
				p.fields[n.ID] = v
			}
		}
		p.nodes = append(p.nodes, n)
		for _, child := range n.Children {
			walk(child)
		}
	}
	walk(d.Content)
	if budget < 0 || sensitive && hasInput {
		return &enginePrompt{dialog: d, restricted: true}
	}
	return p
}

func (p *enginePrompt) payload(kind string, data map[string]any) (map[string]any, bool) {
	out := map[string]any{"dialog": p.dialog.ID, "type": kind}
	if kind == "cancel" {
		return out, true
	}
	if p.restricted {
		return nil, false
	}
	for k, v := range data {
		out[k] = v
	}
	if len(p.fields) > 0 {
		fields := make(map[string]string, len(p.fields))
		for id, field := range p.fields {
			v := strings.TrimSpace(field.draft.Peek())
			if actionText(v) != v {
				return nil, false
			}
			fields[strconv.Itoa(id)] = v
		}
		out["inputs"] = fields
	}
	return out, true
}

type enginePrompts []*enginePrompt

func (stack enginePrompts) top() *enginePrompt {
	if len(stack) == 0 {
		return nil
	}
	return stack[len(stack)-1]
}

func (stack enginePrompts) apply(ev tvbox.CompanionUIEvent) enginePrompts {
	if ev.Type == "dismiss" {
		if ev.ID == 0 && len(stack) > 0 {
			return slices.Delete(stack, len(stack)-1, len(stack))
		}
		return slices.DeleteFunc(stack, func(p *enginePrompt) bool { return p.dialog.ID == ev.ID })
	}
	if ev.Dialog == nil || ev.Type != "show" && ev.Type != "update" {
		return stack
	}
	for i, p := range stack {
		if p.dialog.ID == ev.Dialog.ID {
			if ev.Type == "show" {
				p = nil // A reused ID must not inherit edits from an earlier dialog.
			}
			stack[i] = newEnginePrompt(ev.Dialog, p)
			return stack
		}
	}
	if len(stack) < 8 && ev.Type == "show" {
		return append(stack, newEnginePrompt(ev.Dialog, nil))
	}
	return stack
}

func (a *app) engineDialogs() {
	if a.api == nil || a.api.direct == nil || a.api.direct.engineManager == nil {
		return
	}
	c := a.api.direct.engineManager.client
	if c == nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ui.OnCleanup(cancel)
	owner, view := a.api, ui.Current()
	valid := func() bool { return ctx.Err() == nil && owner == a.api }
	current := ui.NewSignal[*enginePrompt](nil)
	var stack enginePrompts
	var base string
	go pollEngineDialogs(ctx, c, func(endpoint string, resp tvbox.CompanionUIEventsResp) {
		view.Post(func() {
			if !valid() {
				return
			}
			if resp.Reset || base != endpoint {
				stack = nil
				base = endpoint
			}
			for _, ev := range resp.Events {
				if ev.Type == "toast" {
					if msg := actionText(ev.Text); msg != "" {
						view.AddToast(ui.Toast{ID: "t3", Title: "本机插件 · " + msg})
					}
				}
				stack = stack.apply(ev)
			}
			current.Set(stack.top())
		})
	})
	ui.Dynamic(func() {
		p := current.Get()
		if p == nil {
			return
		}
		open, busy, note := ui.NewSignal(true), ui.NewSignal(false), ui.NewSignal("")
		send := func(kind string, data map[string]any) {
			if !valid() || current.Peek() != p || kind != "cancel" && busy.Peek() {
				return
			}
			body, ok := p.payload(kind, data)
			if !ok {
				note.Set("仅支持简短的普通配置，请勿输入地址或登录信息")
				return
			}
			endpoint := base
			if kind == "cancel" {
				stack = stack.apply(tvbox.CompanionUIEvent{Type: "dismiss", ID: p.dialog.ID})
				current.Set(stack.top())
			} else {
				busy.Set(true)
				note.Set("")
			}
			go func() {
				req, stop := context.WithTimeout(ctx, 5*time.Second)
				defer stop()
				ok := runningDialogEngine(c) == endpoint && c.SendCompanionUIInput(req, body) == nil
				view.Post(func() {
					if valid() && current.Peek() == p {
						busy.Set(false)
						if !ok {
							note.Set("插件未响应，请重试或关闭弹窗")
						}
					}
				})
			}()
		}
		ui.Watch(open.Get, func(on, _ bool) {
			if !on {
				send("cancel", nil)
			}
		})
		ui.Dialog(open, func(panel ui.Element) {
			panel.Style(s.Width(460), s.MaxWidth(s.Fill), s.Height(460), s.MaxHeight(s.Fill), s.Padding(14), s.Gap(8)).Children(func() {
				ui.Text("本机插件 · " + firstNonempty(actionText(p.dialog.Title), "配置")).Style(titleStyle)
				ui.Text("内容来自订阅插件，请勿提交密码或登录凭据。").Style(mutedStyle)
				vodScroll(func() { p.controls(busy, send) })
				ui.Text(note).Style(mutedStyle)
				ui.Button("关闭插件弹窗").Style(touchStyle).OnClick(func() { open.Set(false) })
			})
		})
	})
}

func (p *enginePrompt) controls(busy *ui.Signal[bool], send func(string, map[string]any)) {
	if p.restricted {
		ui.Text("此表单过大或涉及登录信息，请使用官网或网盘伴侣配置。").Style(mutedStyle)
		return
	}
	button := func(label string, enabled bool, kind string, data map[string]any) {
		if label != "" {
			ui.Button(label).Style(touchStyle).Disabled(func() bool { return !enabled || busy.Get() }).OnClick(func() { send(kind, data) })
		}
	}
	if msg := actionText(p.dialog.Message); msg != "" {
		ui.Text(msg)
	}
	if list := p.dialog.List; list != nil {
		for i, v := range list.Items {
			label := actionText(v)
			if label != "" && (list.Mode == "single" && list.Checked == i || list.Mode == "multi" && i < len(list.CheckedMulti) && list.CheckedMulti[i]) {
				label = "已选 · " + label
			}
			button(label, true, "item", map[string]any{"index": i})
		}
	}
	for _, n := range p.nodes {
		label := actionText(n.Text)
		switch n.Kind {
		case "input":
			if f, ok := p.fields[n.ID]; ok && n.Enabled {
				ui.TextInput(f.draft).Autocorrect(false).ReadOnly(busy).
					Placeholder(actionText(n.Hint)).
					OnSubmit(func() { send("submit", map[string]any{"view": n.ID}) }).
					Label(firstNonempty(actionText(n.Hint), "配置值")).
					Style(s.Width(s.Fill), s.MinHeight(44))
			}
		case "select":
			for i, v := range n.Options {
				opt := actionText(v)
				if opt != "" && i == n.Selected {
					opt = "已选 · " + opt
				}
				button(opt, n.Enabled, "select", map[string]any{"view": n.ID, "index": i})
			}
		case "check", "radio", "switch":
			if label != "" && n.Checked {
				label = "已选 · " + label
			}
			button(label, n.Enabled, "check", map[string]any{"view": n.ID, "checked": !n.Checked})
		case "image":
			ui.Text("无法确认插件图片来源，请通过网盘官网或伴侣登录。").Style(mutedStyle)
		case "progress":
			if n.Indeterminate || n.Max <= 0 {
				ui.Text("处理中…")
			} else {
				ui.Text(fmt.Sprintf("进度 %d / %d", n.Value, n.Max))
			}
		case "text", "button":
			if n.Kind == "button" || n.Clickable {
				button(label, n.Enabled, "click", map[string]any{"view": n.ID})
			} else if label != "" {
				ui.Text(label)
			}
		}
	}
	for _, b := range p.dialog.Buttons {
		button(actionText(b.Text), b.Enabled, "button", map[string]any{"which": b.Which})
	}
}
