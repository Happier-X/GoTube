package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODDriveLoginTarget(t *testing.T) {
	c := vodCursor{watchFilm(), 0, 1}
	if newVODDriveRetry(c, 1, errVODExhausted) != nil {
		t.Fatal("unrelated source")
	}
	c.film.detail.Routes[0].Flag = "夸父#1"
	for _, err := range []error{nil, context.Canceled, context.DeadlineExceeded, errVODPlugin, errVODChanged, spiderIssue("digest"), driveShare{provider: "夸克网盘", link: "https://other.example/s/abc"}} {
		if newVODDriveRetry(c, 1, err) != nil {
			t.Fatal("unexpected retry", err)
		}
	}
	req := newVODDriveRetry(c, 47, errVODParse)
	if req == nil || req.target != driveHomes[0] || req.share || req.cursor != c || req.at != 47*time.Second {
		t.Fatal(req)
	}
	share, ok := parseDriveShare("https://pan.baidu.com/s/private?pwd=test")
	if !ok {
		t.Fatal("share")
	}
	req = newVODDriveRetry(c, 1, share)
	if req == nil || !req.share || req.target != share {
		t.Fatal("provider must follow official share")
	}
	c.film.detail.Routes[0].Flag = "天翼网盘"
	c.film.hit.source.sel.cfg.Sites = []tvbox.Site{{Type: tvbox.SiteSpider, Name: "设置中心"}}
	if req = newVODDriveRetry(c, 2, errVODExhausted); req == nil || req.target.link != "" {
		t.Fatal("use configuration center only")
	}
}

func TestVODDriveReplayPanel(t *testing.T) {
	c := vodCursor{watchFilm(), 0, 1}
	c.film.detail.Routes[0].Flag = "夸父#1"
	c.film.hit.source.sel.cfg.Sites = []tvbox.Site{{Type: tvbox.SiteSpider, Name: "配置中心"}}
	share, _ := parseDriveShare("https://pan.quark.cn/s/private?pwd=test")
	req := newVODDriveRetry(c, 47, share)
	pending := ui.NewSignal(req)
	file := ui.NewSignal("")
	client := &apiClient{base: "https://site.example", token: "signed-in"}
	a := &app{api: client}
	st := &tvbox.State{Subscriptions: []tvbox.Subscription{c.film.hit.source.sel.sub}}
	m := &vodManager{task: mobileTask{a: a, ctx: t.Context(), busy: ui.NewSignal(false), status: ui.NewSignal("")}, state: ui.NewSignal(st)}
	count := 0
	current := c
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			m.driveRetryPanel(pending, file, func(v vodCursor) bool { return current == v }, func(v vodCursor, at time.Duration) {
				count++
				if pending.Peek() != nil || v != c || at != 47*time.Second {
					t.Fatal("lost original request")
				}
			})
		})
	}, 390, 1500)
	defer tt.Close()
	if !tt.HasText("网盘登录后重试 · 第2集") || !tt.HasText("订阅配置中心 · 配置中心") || strings.Contains(strings.Join(tt.Texts(), " "), "private") {
		t.Fatal(tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		if tt.Click(label) != nil {
			t.Fatal(label, tt.Texts())
		}
		tt.Advance(time.Millisecond * 50)
	}
	current.index = 2
	click("重试本集")
	current = c
	a.api = &apiClient{token: "other"}
	click("重试本集")
	a.api = client
	m.state.Set(&tvbox.State{})
	click("重试本集")
	m.state.Set(st)
	if count != 0 {
		t.Fatal("stale retry")
	}
	click("重试本集")
	if count != 1 || tt.HasText("重试本集") {
		t.Fatal("expected one attempt", tt.Texts())
	}
	pending.Set(newVODDriveRetry(c, 47, share))
	tt.Advance(time.Second)
	if count != 1 {
		t.Fatal("automatic retry loop")
	}
	click("取消重试")
	if pending.Peek() != nil || count != 1 {
		t.Fatal("cancel failed")
	}
}
