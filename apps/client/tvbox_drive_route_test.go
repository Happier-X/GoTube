package main

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODDriveEmptyRouteRefresh(t *testing.T) {
	p := testVOD(t, nil)
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	p.api = c
	source := cmsSite{Key: "tb_jar_12345678901234567890", Plugin: &phoneSpider{SiteKey: "box", Spider: "Example", Jar: "https://p.example/j.jar", SHA256: strings.Repeat("a", 64)}}
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{source}})
	sel := openVODFixture(t, p, `{"spider":"https://p.example/j.jar","sites":[{"key":"box","type":3,"api":"csp_Example"},{"key":"panconfig","name":"网盘设置","type":3,"api":"csp_Config"}]}`)
	const locked = `{"vod_id":"7","vod_name":"剧","vod_play_from":"主线$$$夸克#2$$$天翼网盘","vod_play_url":"正片$main$$$$$$"}`
	const unlocked = `{"vod_id":"7","vod_name":"剧","vod_play_from":"夸克#1$$$主线$$$天翼网盘$$$夸克#2","vod_play_url":"其他$wrong$$$正片$main$$$$$$第一集$new1#第二集$new2"}`
	var calls atomic.Int32
	started, canceled := make(chan struct{}), make(chan struct{})
	c.direct.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op != "detail" || value != "7" {
			t.Errorf("unexpected %s %s", op, value)
			return "", errSpider
		}
		switch calls.Add(1) {
		case 1, 3:
			return locked, nil
		case 2:
			close(started)
			<-ctx.Done()
			close(canceled)
		}
		return unlocked, nil
	}
	d, err := p.film(t.Context(), vodHit{source: vodSource{sel, vodPage{site: sel.cfg.Sites[0]}}, item: searchResult{ID: "7"}})
	if err != nil || len(d.detail.Routes) != 3 || len(d.detail.Routes[1].Episodes) != 0 {
		t.Fatal(d, err)
	}
	d.legacySiteKey = "old-site"
	d.alternatives = []vodHit{d.hit}
	a := &app{api: c}
	state := tvbox.NewStore(p.dir).LoadState()
	m := &vodManager{task: mobileTask{a: a, ctx: t.Context(), busy: ui.NewSignal(false), status: ui.NewSignal("")}, profile: p, state: ui.NewSignal(&state)}
	detail, route, file := ui.NewSignal(d), ui.NewSignal(0), ui.NewSignal("")
	var chosen string
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			ui.Dynamic(func() {
				vodEpisodes(detail.Get().detail, m.task.busy, route, func() {}, func(home driveShare) {
					m.driveRoutePanel(detail, route, file, home)
				}, func(flag string, ep tvbox.Episode) { chosen = flag + "/" + ep.URL })
			})
		})
	}, 660, 1300)
	defer tt.Close()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err, tt.Texts())
		}
		tt.Advance(time.Millisecond * 32)
	}
	wait := func(label string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !tt.HasText(label) {
			if time.Now().After(deadline) {
				t.Fatal(label, tt.Texts(), calls.Load())
			}
			time.Sleep(time.Millisecond)
			tt.Advance(time.Millisecond * 32)
		}
	}
	const refresh = "已完成授权，刷新分集"
	click("天翼网盘")
	if !tt.HasText("订阅配置中心 · 网盘设置") || !tt.HasText(refresh) {
		t.Fatal(tt.Texts())
	}
	click("夸克#2")
	a.api = newAPIClient("https://site.example", "other")
	click(refresh)
	a.api = c
	m.state.Set(&tvbox.State{})
	click(refresh)
	m.state.Set(&state)
	if calls.Load() != 1 {
		t.Fatal("stale request reached provider")
	}
	click(refresh)
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal(tt.Texts())
	}
	click("主线")
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("old route still active")
	}
	click("夸克#2")
	click(refresh)
	wait("未找到当前线路的分集，请核对网盘授权后重试")
	if detail.Peek() != d || route.Peek() != 1 || calls.Load() != 3 {
		t.Fatal("lost original selection")
	}
	click(refresh)
	wait("第二集")
	fresh := detail.Peek()
	if fresh == d || route.Peek() != 3 || fresh.legacySiteKey != "old-site" || len(fresh.alternatives) != 1 || chosen != "" || tt.HasText(refresh) || calls.Load() != 4 {
		t.Fatal(route.Peek(), chosen, tt.Texts())
	}
	click("第二集")
	if chosen != "夸克#2/new2" {
		t.Fatal(chosen)
	}
}

func TestVODDriveRouteIndex(t *testing.T) {
	line := tvbox.PlayRoute{Flag: "夸克#2", Episodes: []tvbox.Episode{{URL: "new"}}}
	other := tvbox.PlayRoute{Flag: "夸克#1", Episodes: line.Episodes}
	for _, routes := range [][]tvbox.PlayRoute{nil, {other}, {line, line}, {line, {Flag: line.Flag}}, {{Flag: line.Flag}, other}} {
		if driveRouteIndex(routes, line.Flag) != -1 {
			t.Fatal(routes)
		}
	}
}
