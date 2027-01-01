package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestDPCatalogOrigin(t *testing.T) {
	m := vodManager{profile: vodProfile{dir: t.TempDir()}, task: mobileTask{busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	var chosen dpBrowsePage
	tt := newTestUI(t, func() {
		ui.Column().Style(pageStyle).Children(func() { m.dpConnect(func(p dpBrowsePage) { chosen = p }) })
	}, 390, 844)
	defer tt.Close()
	if err := tt.Click("连接并浏览"); err != nil || m.task.status.Peek() == "" || chosen.client != nil {
		t.Fatal(err, tt.Texts())
	}
	const addr = "https://media.example.org"
	for _, f := range [][2]string{{"MyDouyin Web 地址", addr}, {"访问口令（选填）", "test-password"}} {
		if err := tt.Click(f[0]); err != nil {
			t.Fatal(err)
		}
		tt.Type(f[1])
	}
	if err := tt.Click("连接并浏览"); err != nil || chosen.channel != "home" || chosen.client == nil || chosen.client.origin != addr {
		t.Fatal(err, m.task.status.Peek())
	}
	if chosen.client.password != "test-password" {
		t.Fatal("Web password was not passed to the client")
	}
	if m.profile.dpOrigin() != "" {
		t.Fatal("saved address before connection")
	}
	if err := m.profile.rememberDP(chosen.client); err != nil || m.profile.dpOrigin() != addr {
		t.Fatal(err)
	}
	path := filepath.Join(m.profile.dir, "dongpian-origin")
	if b, err := os.ReadFile(path); err != nil || string(b) != addr {
		t.Fatal("origin file must contain just the service origin")
	}
	if err := os.WriteFile(path, []byte(addr+"?secret=test"), 0600); err != nil || m.profile.dpOrigin() != "" {
		t.Fatal("invalid saved origin accepted")
	}
}

func TestDPCatalogBack(t *testing.T) {
	m := vodManager{profile: vodProfile{dir:t.TempDir()}, task:mobileTask{busy:ui.NewSignal(false),status:ui.NewSignal("")},state:ui.NewSignal(&tvbox.State{})}
	back := false
	tt:=newTestUI(t,func(){
		ui.Column().Style(pageStyle).Children(func(){m.dpCatalog(func(){back=true})})
	},360,740)
	defer tt.Close()
	if err:=tt.Click("连接并浏览"); err!=nil || m.task.status.Peek()=="" {t.Fatal(err,tt.Texts())}
	if err:=tt.Click("返回");err!=nil||!back {t.Fatal(err,tt.Texts())}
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
