package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODDriveRefreshAfterLogin(t *testing.T) {
	ctx := t.Context()
	p := testVOD(t, nil)
	c := newAPIClient("https://site.example", "test")
	p.api = c
	c.direct = newDirectCatalog()
	source := cmsSite{Key: "tb_jar_12345678901234567890", Plugin: &phoneSpider{SiteKey: "box", Spider: "Example", Jar: "https://p.example/j.jar", SHA256: strings.Repeat("a", 64)}}
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{source}})
	sel := openVODFixture(t, p, `{"spider":"https://p.example/j.jar","sites":[{"key":"box","type":3,"api":"csp_Example"}]}`)
	line := "第1集$old1#第2集$old2"
	c.direct.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" && value == "7" {
			return `{"vod_id":"7","vod_name":"剧","vod_play_from":"夸克","vod_play_url":"` + line + `"}`, nil
		}
		if op != "play" || flag != "夸克" || ctx.Value(spiderDetailIDKey{}) != "7" {
			t.Fatal(op, value, flag)
		}
		switch value {
		case "old2":
			return `{"url":"https://pan.quark.cn/s/test"}`, nil
		case "new2":
			return `{"url":"https://cdn.example/two.mp4"}`, nil
		}
		t.Fatal(value)
		return "", errSpider
	}
	d, err := p.film(ctx, vodHit{source: vodSource{sel, vodPage{site: sel.cfg.Sites[0]}}, item: searchResult{ID: "7"}})
	if err != nil {
		t.Fatal(err)
	}
	original := vodCursor{d, 0, 1}
	resolve := func(v vodCursor) (*libraryPlayback, error) {
		return newVODPrimary(v.film, v.line().Flag, v.episode()).next(ctx, p, c.base)
	}
	_, err = resolve(original)
	req := newVODDriveRetry(original, 47, err)
	if req == nil || !req.share {
		t.Fatal(err)
	}
	line = "第2集$new2#第1集$new1"
	next, err := req.refresh(ctx, p)
	if err != nil || next.index != 0 || next.episode().URL != "new2" || original.episode().URL != "old2" {
		t.Fatal(err, next)
	}
	if v, err := resolve(next); err != nil || v.media != "https://cdn.example/two.mp4" {
		t.Fatal(err, v)
	}
	line = "第2集$a#第2集$b"
	if _, err := req.refresh(ctx, p); !errors.Is(err, errVODDriveEpisode) {
		t.Fatal(err)
	}
	changed := *source.Plugin
	changed.SHA256 = strings.Repeat("b", 64)
	source.Plugin = &changed
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{source}})
	if _, err := req.refresh(ctx, p); !errors.Is(err, errVODChanged) {
		t.Fatal(err)
	}
}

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
