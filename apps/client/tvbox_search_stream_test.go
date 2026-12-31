package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODSearchProgress(t *testing.T) {
	release := make(chan struct{})
	p := testVOD(t, func(req *http.Request) string {
		if req.URL.Host == "slow.example" {
			select {
			case <-release:
			case <-req.Context().Done():
				return ""
			}
		}
		return `{"list":[{"vod_id":"7","vod_name":"星河"}]}`
	})
	if _, err := p.importText(t.Context(), `{"sites":[{"key":"s","name":"慢站","type":1,"api":"https://slow.example/api"},{"key":"f","name":"快站","type":1,"api":"https://fast.example/api"}]}`, "测试"); err != nil {
		t.Fatal(err)
	}
	st := tvbox.NewStore(p.dir).LoadState()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var first *vodSearchResult
	r, err := p.searchStream(ctx, st, "星河", nil, func(r *vodSearchResult) {
		if first == nil && len(r.groups) > 0 {
			first = r
			close(release)
		}
	})
	if err != nil || first == nil || first.done != 1 || first.total != 2 || len(first.sources) != 1 || len(first.groups[0].items) != 1 || !strings.Contains(first.progress(), "站点 1/2") {
		t.Fatal(first, err)
	}
	if r.done != 2 || r.completed != 2 || len(r.groups[0].items) != 2 || !strings.Contains(r.groups[0].items[0].SourceName, "慢站") {
		t.Fatal(r)
	}
	ctx2, stop := context.WithCancel(t.Context())
	defer stop()
	_, err = p.searchStream(ctx2, st, "旧词", nil, func(r *vodSearchResult) { stop() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestVODSearchLibraries(t *testing.T) {
	dir := t.TempDir()
	store := tvbox.NewStore(dir)
	lib := tvbox.RemoteLibrary{BaseURL: "https://library.example/", Kind: tvbox.RemoteOpenList, Token: "ignored"}
	for range 2 {
		if err := editSearchLibrary(store, lib, true); err != nil {
			t.Fatal(err)
		}
	}
	libs := tvbox.NewStore(dir).LoadState().Libraries
	if len(libs) != 1 || libs[0].Token != "" {
		t.Fatal(libs)
	}
	for _, bad := range []tvbox.RemoteLibrary{{Kind: livePlaylist, BaseURL: lib.BaseURL}, {Kind: tvbox.RemoteWebDAV, BaseURL: "https://127.0.0.1/"}, {Kind: lib.Kind, BaseURL: "https://library.example/?token=bad"}} {
		if editSearchLibrary(store, bad, true) == nil {
			t.Fatal(bad)
		}
	}
	p := vodProfile{http: &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "library.example" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error(r.URL)
			return nil, errCMS
		}
		var body string
		switch r.URL.Path {
		case "/api/fs/search":
			body = `{"code":200,"data":{"content":[{"name":"星河.mp4","parent":"/电影"},{"name":"星河.txt"}]}}`
		case "/api/fs/get":
			body = `{"code":200,"data":{"raw_url":"https://cdn.example/video.mp4"}}`
		case "/api/fs/list":
			body = `{"code":200,"data":{"content":[]}}`
		default:
			t.Error(r.URL)
			return nil, errCMS
		}
		res := updateResponse(200, body)
		res.Request = r
		return res, nil
	})}}
	r, err := p.searchStream(t.Context(), tvbox.State{}, "星河", libs, nil)
	if err != nil || len(r.files) != 1 || r.librariesDone != 1 || r.files[0].entry.Path != "/电影/星河.mp4" {
		t.Fatal(r, err)
	}
	page := libraryPage{lib: r.files[0].lib}
	video, err := page.fetch(t.Context(), p.http, r.files[0].entry.Path)
	if err != nil || video.media != "https://cdn.example/video.mp4" {
		t.Fatal(err, video)
	}
	if err := editSearchLibrary(store, lib, false); err != nil || len(store.LoadState().Libraries) != 0 {
		t.Fatal(err)
	}
}

func TestVODProbeManagedSites(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string {
		if r.URL.Host == "bad.example" {
			return "bad"
		}
		return `{"class":[{"type_id":"1","type_name":"电影"}],"list":[]}`
	})
	sites := []tvbox.Site{{Type: tvbox.SiteCMSJSON, API: "https://ok.example/api"}, {Type: tvbox.SiteCMSJSON, API: "https://bad.example/api"}, {Type: tvbox.SiteSpider, API: "https://plugin.example/index.js"}}
	probes := map[int]tvbox.SiteProbe{}
	p.probeSites(t.Context(), sites, func(i int, r tvbox.SiteProbe) { probes[i] = r })
	if len(probes) != 3 || !probes[0].OK || probes[0].CategoryCount != 1 || probeLabel(probes[1]) != "失败" || probeLabel(probes[2]) != "未授权" {
		t.Fatal(probes)
	}
	ctx, stop := context.WithCancel(t.Context())
	stop()
	p.probeSites(ctx, sites, func(i int, r tvbox.SiteProbe) { t.Error("cancelled", i) })
}

func TestVODFolderTrailUI(t *testing.T) {
	page := ui.NewSignal(&vodPage{site: tvbox.Site{Name: "站点"}, categories: []tvbox.Category{{ID: "a", Name: "电影"}}, category: "a", page: 3, filters: map[string]string{"year": "2026"}, items: []tvbox.Vod{{ID: "b", Title: "合集", Folder: true}}})
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			ui.Dynamic(func() {
				(&vodManager{}).vodItems(page.Get(), ui.NewSignal(""), ui.NewSignal(false), func(next vodPage) {
					next.items = []tvbox.Vod{{ID: "c", Title: "系列", Folder: true}}
					page.Set(&next)
				}, func(tvbox.Vod) { t.Error("folder opened as film") })
			})
		})
	}, 390, 844)
	defer tt.Close()
	for _, label := range []string{"合集", "系列", "返回上一级", "系列", "电影 ›"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, tt.Texts(), err)
		}
		tt.Advance(time.Second)
	}
	if p := page.Peek(); p.parent != nil || p.page != 3 || p.category != "a" || p.filters["year"] != "2026" {
		t.Fatal(p)
	}
}

func TestVODLocalSearchHistoryUI(t *testing.T) {
	for _, mobile := range []bool{false, true} {
		name := "Windows"
		if mobile {
			name = "Android"
		}
		t.Run(name, func(t *testing.T) { testVODHistoryUI(t, mobile) })
	}
}

func testVODHistoryUI(t *testing.T, mobile bool) {
	store := &deviceStore{dir: t.TempDir()}
	a := &app{store: store, api: &apiClient{base: "https://site.example"}, username: ui.NewSignal("user"), aggregateSearch: ui.NewSignal(true), exactSearch: ui.NewSignal(false)}
	query := ui.NewSignal("旧词")
	submit := "搜索"
	if mobile {
		a.mobileConfig = ui.NewSignal(androidHomeConfig{})
		submit = "提交搜索"
	}
	tt := newTestUI(t, func() { ui.Column().Children(func() { a.subscriptionSearch(query, false) }) }, 390, 844)
	defer tt.Close()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err, tt.Texts())
		}
	}
	wait := func(label string) {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for !tt.HasText(label) {
			if time.Now().After(deadline) {
				t.Fatal(label, tt.Texts())
			}
			runtime.Gosched()
			tt.Advance(16 * time.Millisecond)
		}
	}
	click(submit)
	query.Set("新词")
	click(submit)
	wait("0 部影片 · 已搜索 0 个站点")
	click("清除")
	wait("本机搜索历史")
	path := filepath.Join(vodProfileDir(store, a.api.base, "user"), "search")
	st := tvbox.NewStore(path).LoadState()
	if strings.Join(st.SearchHistory, ",") != "新词,旧词" {
		t.Fatal(st.SearchHistory)
	}
	click("旧词")
	wait("0 部影片 · 已搜索 0 个站点")
	click("清除")
	wait("本机搜索历史")
	click("删除搜索记录 新词")
	<-a.searchWrite
	tt.Advance(time.Second)
	if tt.HasText("新词") || len(tvbox.NewStore(path).LoadState().SearchHistory) != 1 {
		t.Fatal(tt.Texts())
	}
	click("清空搜索历史")
	tt.Advance(time.Second)
	click("确认")
	<-a.searchWrite
	tt.Advance(time.Second)
	if tt.HasText("本机搜索历史") || len(tvbox.NewStore(path).LoadState().SearchHistory) != 0 {
		t.Fatal(tt.Texts())
	}
}

func TestVODProbeUI(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string { return "invalid" })
	sites := []tvbox.Site{{Name: "电影", Type: tvbox.SiteCMSJSON, API: "https://movies.example/api"}, {Name: "脚本", Type: tvbox.SiteSpider, API: "https://plugin.example/one.js"}}
	var selected string
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			m := vodManager{profile: p, task: (&app{}).task()}
			m.siteList(sites, "unselected", func(next vodPage) { selected = next.site.Name })
		})
	}, 390, 844)
	defer tt.Close()
	if err := tt.Click("一键测速"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	deadline := time.Now().Add(3 * time.Second)
	for !tt.HasText("已测 2/2") {
		if time.Now().After(deadline) {
			t.Fatal(tt.Texts())
		}
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
	}
	if !tt.HasText("未授权") || !tt.HasText("失败") || tt.Click("电影 · CMS JSON") != nil || selected != "电影" {
		t.Fatal(selected, tt.Texts())
	}
}
