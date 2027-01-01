package main

import (
	"slices"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestDPSourceAction(t *testing.T) {
	a := &app{router: ui.NewRouter("/search")}
	tt := newTestUI(t, func() { ui.Column().Style(pageStyle).Children(func() { a.dpSourceAction(" 心诉  第四集 ") }) }, 360, 740)
	defer tt.Close()
	if err := tt.Click("在懂片帝中查找"); err != nil {
		t.Fatal(err)
	}
	if a.router.Path() != "/dongpian" || a.router.Query("pick") != "1" || a.vodNav.find("1").query != "心诉 第四集" || len(tt.OpenedURLs()) != 0 {
		t.Fatal("unexpected source navigation")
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
