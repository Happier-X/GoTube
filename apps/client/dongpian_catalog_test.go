package main

import (
	"errors"
	"slices"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestDPWebsite(t *testing.T) {
	for _, width := range []float32{360, 840, 1280} {
		tt := newTestUI(t, func() { ui.Column().Style(pageStyle).Children(dpWebsite) }, width, 640)
		if len(tt.OpenedURLs()) != 0 {
			t.Fatal("unexpected automatic navigation")
		}
		tt.FailOpenURL(errors.New("no browser"))
		if err := tt.Click("打开懂片帝官网"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click("复制官网地址"); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Frame()
		const home = "https://www.dongpian.ai"
		if tt.Clipboard() != home || !slices.Equal(tt.OpenedURLs(), []string{home}) {
			t.Fatal("expected only the public homepage")
		}
		tt.FailOpenURL(nil)
		if err := tt.Click("打开懂片帝官网"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if slices.Contains(tt.Texts(), "复制官网地址") || !slices.Equal(tt.OpenedURLs(), []string{home, home}) {
			t.Fatal("unexpected retry state", tt.Texts())
		}
		tt.Close()
	}
}

func TestDPBuiltinEntry(t *testing.T) {
	m := vodManager{task: mobileTask{busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	var key string
	var remember bool
	saved := ui.NewSignal(false)
	tt := newTestUI(t, func() {
		ui.Column().Style(pageStyle).Children(func() { m.dpConnect(saved, func(k string, r bool) { key, remember = k, r }) })
	}, 360, 740)
	defer tt.Close()
	if err := tt.Click("验证并加载推荐"); err != nil || m.task.status.Peek() == "" {
		t.Fatal(err)
	}
	if err := tt.Click("API 密钥"); err != nil {
		t.Fatal(err)
	}
	tt.Type("fixture")
	if err := tt.Click("打开懂片帝官网"); err != nil || key != "" || !slices.Equal(tt.OpenedURLs(), []string{dpOrigin}) {
		t.Fatal("website action submitted credentials or opened an unexpected URL")
	}
	if err := tt.Click("验证并加载推荐"); err != nil || key != "fixture" || !remember {
		t.Fatal(err, tt.Texts())
	}
	saved.Set(true)
	tt.Frame()
	if err := tt.Click("用已保存的密钥重试"); err != nil || key != "" || remember {
		t.Fatal(err)
	}
}

func TestDPCatalogNavigation(t *testing.T) {
	m := vodManager{task: mobileTask{busy: ui.NewSignal(false)}}
	p := dpBrowsePage{keyword: "心诉", cursors: []string{"", "page2"}, next: "page3", items: []tvbox.Vod{{ID: "work", Title: "心诉"}}}
	var target dpBrowsePage
	var id string
	for _, width := range []float32{390, 840, 1280} {
		tt := newTestUI(t, func() {
			ui.Column().Style(pageStyle).Children(func() {
				m.dpResults(p, ui.NewSignal(" 新片 "), func(q dpBrowsePage) { target = q }, func(item tvbox.Vod) { id = item.ID })
			})
		}, width, 844)
		id = ""
		if err := tt.Click("心诉"); err != nil || id != "work" {
			t.Fatal(err, tt.Texts())
		}
		if err := tt.Click("下一页"); err != nil || target.keyword != "心诉" || !slices.Equal(target.cursors, []string{"", "page2", "page3"}) || len(target.items) != 0 {
			t.Fatal(err, target)
		}
		if err := tt.Click("上一页"); err != nil || !slices.Equal(target.cursors, []string{""}) {
			t.Fatal(err, target)
		}
		if err := tt.Click("剧集"); err != nil || target.channel != "series" || target.keyword != "" || len(target.cursors) != 0 {
			t.Fatal(err, target)
		}
		if err := tt.Click("搜索"); err != nil || target.keyword != "新片" || len(target.cursors) != 0 {
			t.Fatal(err, target)
		}
		tt.Close()
	}
	p.next = "page2"
	if _, ok := p.move(true); ok {
		t.Fatal("repeated gateway cursor allowed")
	}
}
