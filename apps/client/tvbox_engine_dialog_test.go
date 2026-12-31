package main

import (
	"context"
	"reflect"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestEngineDialogState(t *testing.T) {
	form := func(value string) *tvbox.CompanionUIDialog {
		return &tvbox.CompanionUIDialog{ID: 1, Title: "画质", Content: &tvbox.CompanionUINode{ID: 8, Kind: "input", Enabled: true, Hint: "偏好", Text: value}}
	}
	var stack enginePrompts
	stack = stack.apply(tvbox.CompanionUIEvent{Type: "show", Dialog: form("标清")})
	stack.top().fields[8].draft.Set("高清")
	stack = stack.apply(tvbox.CompanionUIEvent{Type: "show", Dialog: &tvbox.CompanionUIDialog{ID: 2}})
	stack = stack.apply(tvbox.CompanionUIEvent{Type: "update", Dialog: form("标清")})
	if stack.top().dialog.ID != 2 {
		t.Fatal("an update covered a newer dialog")
	}
	stack = stack.apply(tvbox.CompanionUIEvent{Type: "dismiss"})
	got, ok := stack.top().payload("button", map[string]any{"which": -1})
	want := map[string]any{"type": "button", "dialog": 1, "which": -1, "inputs": map[string]string{"8": "高清"}}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	stack = stack.apply(tvbox.CompanionUIEvent{Type: "update", Dialog: form("自动")})
	if stack.top().fields[8].draft.Peek() != "自动" {
		t.Fatal("server edit ignored")
	}
	stack.top().fields[8].draft.Set("https://example.invalid/")
	if _, ok := stack.top().payload("button", nil); ok {
		t.Fatal("unexpected URL input")
	}
	if got, ok := stack.top().payload("cancel", nil); !ok || len(got) != 2 {
		t.Fatal("cancel includes input")
	}
	stack = stack.apply(tvbox.CompanionUIEvent{Type: "dismiss", ID: 1})
	for _, kind := range []string{"update", "openUri", "clipboard"} {
		stack = stack.apply(tvbox.CompanionUIEvent{Type: kind, Dialog: form("未选")})
	}
	if stack.top() != nil {
		t.Fatal("reopened canceled dialog")
	}
	for _, d := range []*tvbox.CompanionUIDialog{
		form("password"),
		{Content: &tvbox.CompanionUINode{Kind: "input", Password: true, Enabled: true}},
		{List: &tvbox.CompanionUIList{Items: make([]string, 129)}},
	} {
		if p := newEnginePrompt(d, nil); !p.restricted {
			t.Fatal("unbounded or sensitive form")
		}
	}
}

func TestEngineDialogControls(t *testing.T) {
	var sent map[string]any
	tt := newTestUI(t, func() {
		p := newEnginePrompt(&tvbox.CompanionUIDialog{
			ID:   7,
			List: &tvbox.CompanionUIList{Mode: "multi", Items: []string{"普通", "优先"}, CheckedMulti: []bool{false, true}},
			Content: &tvbox.CompanionUINode{Kind: "group", Children: []*tvbox.CompanionUINode{
				{Kind: "switch", ID: 3, Enabled: true, Text: "开启"},
				{Kind: "select", ID: 4, Enabled: true, Options: []string{"第一", "第二"}},
			}},
			Buttons: []tvbox.CompanionUIButton{{Which: -1, Enabled: true, Text: "保存"}},
		}, nil)
		ui.Column().Children(func() {
			p.controls(ui.NewSignal(false), func(kind string, data map[string]any) {
				sent, _ = p.payload(kind, data)
			})
		})
	}, 640, 740)
	defer tt.Close()
	for label, want := range map[string]map[string]any{
		"已选 · 优先": {"dialog": 7, "type": "item", "index": 1},
		"开启":      {"dialog": 7, "type": "check", "view": 3, "checked": true},
		"第二":      {"dialog": 7, "type": "select", "view": 4, "index": 1},
		"保存":      {"dialog": 7, "type": "button", "which": -1},
	} {
		if err := tt.Click(label); err != nil || !reflect.DeepEqual(sent, want) {
			t.Fatal(label, err, sent)
		}
	}
}

type restartingDialogService struct {
	engineDialogService
	port  string
	after []int64
}

func (s *restartingDialogService) CompanionStatus() tvbox.CompanionStatus {
	return tvbox.CompanionStatus{Running: true, BaseURL: s.port}
}
func (s *restartingDialogService) CompanionUIEvents(_ context.Context, cursor int64, _ int) (*tvbox.CompanionUIEventsResp, error) {
	s.after = append(s.after, cursor)
	if len(s.after) == 2 {
		s.port = "http://127.0.0.1:12346"
	}
	return &tvbox.CompanionUIEventsResp{Cursor: 42, Events: []tvbox.CompanionUIEvent{{Type: "toast"}}}, nil
}

func TestEngineDialogRestart(t *testing.T) {
	s := &restartingDialogService{port: "https://example.invalid"}
	if runningDialogEngine(s) != "" {
		t.Fatal("external dialog service accepted")
	}
	s.port = "http://127.0.0.1:12345"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	count := 0
	pollEngineDialogs(ctx, s, func(base string, r tvbox.CompanionUIEventsResp) {
		if len(r.Events) != 0 {
			count++
			if base == "http://127.0.0.1:12346" {
				cancel()
			}
		}
	})
	if count != 2 || !reflect.DeepEqual(s.after, []int64{0, 42, 0}) {
		t.Fatal(count, s.after)
	}
}
