package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func testVOD(t *testing.T, respond func(*http.Request) string) vodProfile {
	t.Helper()
	c := newCMSHTTP()
	c.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" || r.URL.Scheme != "https" || r.Host != r.URL.Host || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected request", r.URL)
			return nil, errCMS
		}
		body := respond(r)
		res := updateResponse(200, body)
		res.Request = r
		return res, nil
	})
	return vodProfile{dir: t.TempDir(), http: c}
}

const vodDoc = `{"sites":[{"key":"one","name":"电影","type":1,"api":"https://cms.example/api.php/provide/vod","header":{"User-Agent":"Player","Cookie":"bad","Authorization":"bad","Host":"other.example"}},{"name":"私有","type":1,"api":"https://127.0.0.1/path"},{"type":3,"api":"https://other.example/main.js"},{"type":4,"api":"https://other.example/t4"}],"spider":"https://plugins.example/bad.jar"}`

func TestVODSingleSubscriptionUpgradeAndLateHit(t *testing.T) {
	var sites []string
	for i := 1; i <= 32; i++ {
		sites = append(sites, fmt.Sprintf(`{"type":1,"key":"s%d","api":"https://cms.example/%d"}`, i, i))
	}
	p := testVOD(t, func(r *http.Request) string {
		switch {
		case r.URL.Host == "lists.example":
			return `{"sites":[` + strings.Join(sites, ",") + `]}`
		case r.URL.Path == "/25" && r.URL.Query().Get("wd") == "心诉":
			return `{"list":[{"vod_id":"7","vod_name":"心诉","vod_year":"2026"}]}`
		case r.URL.Path == "/25" && r.URL.Query().Get("ids") == "7":
			return `{"list":[{"vod_id":"7","vod_name":"心诉","vod_play_url":"第4集$https://cdn.example/4.mp4"}]}`
		}
		return `{"list":[]}`
	})
	ctx := t.Context()
	sel, err := p.selectSub(ctx, tvbox.Subscription{URL: "http://lists.example/tv"}, "")
	if err != nil || sel.sub.URL != "https://lists.example/tv" {
		t.Fatal(sel, err)
	}
	report, err := p.importText(ctx, "http://lists.example/tv", "")
	if err != nil || report.duplicates != 1 {
		t.Fatal(report, err)
	}
	r, err := p.search(ctx, tvbox.NewStore(p.dir).LoadState(), "心诉")
	if err != nil || r.completed != 32 || r.skipped != 0 || len(r.groups) != 1 {
		t.Fatal(r, err)
	}
	film, err := p.film(ctx, r.hits(r.groups[0])[0])
	if err != nil || !film.hasEpisodes() || film.detail.Routes[0].Episodes[0].Name != "第4集" {
		t.Fatal(film, err)
	}
	for _, raw := range []string{"http://127.0.0.1/tv", "http://lists.example/tv?key=x", "http://user@lists.example/tv", "http://lists.example:8000/tv"} {
		if allowedVOD(vodInputURL(raw)) {
			t.Fatal(raw)
		}
	}
}

func TestVODBatch(t *testing.T) {
	var calls atomic.Int32
	p := testVOD(t, func(r *http.Request) string {
		calls.Add(1)
		if r.URL.Host != "lists.example" {
			t.Error(r.URL)
		}
		if r.URL.Path == "/bad" {
			return `{"lives":[{"url":"https://other.example/tv"}]}`
		}
		return vodDoc
	})
	ctx := t.Context()
	report, err := p.importText(ctx, `{"urls":[{"name":"甲","url":"https://lists.example/1"},{"url":"https://lists.example/1"},{"url":"https://lists.example/bad"},{"url":"https://127.0.0.1/blocked"},{"url":"http://insecure.example/a"},{"url":"https://user:password@bad.example/x?token=secret"}],"storeHouse":[{"sourceName":"乙","sourceUrl":"https://lists.example/2"}]}`, "")
	if err != nil || report.added != 2 || report.duplicates != 1 || len(report.failed) != 4 || strings.Contains(fmt.Sprint(report.failed), "secret") || strings.Contains(fmt.Sprint(report.failed), "password") {
		t.Fatal(report, err)
	}
	st := tvbox.NewStore(p.dir).LoadState()
	if len(st.Subscriptions) != 2 || st.Subscriptions[0].Name != "甲" || st.Subscriptions[1].Name != "乙" || st.ActiveSubID != st.Subscriptions[0].ID {
		t.Fatal(st)
	}
	before := calls.Load()
	report, err = p.importText(ctx, "改名 https://lists.example/1\n丙：https://lists.example/3", "")
	if err != nil || report.duplicates != 1 || report.added != 1 || calls.Load() != before+1 {
		t.Fatal(report, err)
	}
	st = tvbox.NewStore(p.dir).LoadState()
	if st.Subscriptions[0].Name != "甲" || st.ActiveSubID != st.Subscriptions[2].ID {
		t.Fatal(st)
	}
	before = calls.Load()
	var list strings.Builder
	for i := 0; i < 101; i++ {
		fmt.Fprintf(&list, "https://lists.example/new%d\n", i)
	}
	if _, err = p.importText(ctx, list.String(), ""); err == nil || calls.Load() != before {
		t.Fatal("limit", err)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if _, err = p.importText(stopped, "https://lists.example/new", ""); !errors.Is(err, context.Canceled) || len(tvbox.NewStore(p.dir).LoadState().Subscriptions) != 3 {
		t.Fatal(err)
	}
}

func TestVODInline(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string { t.Error("unexpected fetch", r.URL); return "" })
	ctx := t.Context()
	for _, raw := range []string{vodDoc, `[{"name":"甲","api":"https://library.example/api.php/provide/vod"}]`, "甲|https://a.example/api.php/provide/vod\n乙|https://b.example/api.php/provide/vod"} {
		report, err := p.importText(ctx, raw, "本机")
		if err != nil || report.added != 1 {
			t.Fatal(report, err)
		}
		again, err := p.importText(ctx, raw, "重复")
		if err != nil || again.duplicates != 1 {
			t.Fatal(again, err)
		}
		st := tvbox.NewStore(p.dir).LoadState()
		sub := st.Subscriptions[0]
		file := filepath.Join(p.dir, sub.URL)
		data, err := readVODText(file)
		if err != nil || strings.Contains(data, "bad") || (raw == vodDoc && !strings.Contains(data, "main.js")) || strings.Contains(data, "127.0.0.1") {
			t.Fatal(err, data)
		}
		sel, err := p.selectSub(ctx, sub, "")
		if err != nil || len(sel.cfg.Sites) == 0 || sel.cfg.Sites[0].Type != tvbox.SiteCMSJSON {
			t.Fatal(sel, err)
		}
		if err = p.remove(ctx, sub.ID); err != nil {
			t.Fatal(err)
		}
		if _, err = os.Stat(file); !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	for _, bad := range []string{"", "没找到链接", `{"urls":[{"url":"file:///test"}]}`, `{"sites":[{"api":"http://a.example/api","type":1}]}`} {
		if _, err := p.importText(ctx, bad, ""); err == nil {
			t.Fatal(bad)
		}
	}
	d := &deviceStore{dir: p.dir}
	a := vodProfileDir(d, "site", "user")
	if a == vodProfileDir(d, "site", "other") || a == vodProfileDir(d, "other", "user") || a == liveProfileDir(d, "site", "user") {
		t.Fatal("profiles overlap")
	}
}

func TestVODSelectAndBrowse(t *testing.T) {
	ctx := t.Context()
	p := testVOD(t, func(r *http.Request) string {
		if r.URL.Host == "lists.example" {
			if r.UserAgent() != "Box" {
				t.Error("subscription UA", r.UserAgent())
			}
			switch r.URL.Path {
			case "/root":
				return `{"urls":[{"name":"故障","url":"./bad"},{"name":"可用","url":"./good"},{"name":"备用","url":"./backup"}]}`
			case "/bad":
				return `{"sites":[{"api":"https://127.0.0.1/blocked","type":1}]}`
			case "/good", "/backup":
				return vodDoc
			}
		}
		if r.URL.Host != "cms.example" || r.UserAgent() != "Player" {
			t.Error(r.URL, r.UserAgent())
		}
		q := r.URL.Query()
		switch {
		case q.Get("ids") == "7":
			return `{"list":[{"vod_id":"7","vod_name":"片名","vod_play_from":"线路一$$$m3u8","vod_play_url":"正片$https://cdn.example/a.mp4$$$第一集$https://cdn.example/b.m3u8"}]}`
		case q.Get("wd") == "片名", q.Get("t") == "1" && q.Get("year") == "2026":
			return `{"page":1,"pagecount":2,"list":[{"vod_id":"7","vod_name":"片名"}]}`
		case len(q) == 0:
			return `{"class":[{"type_id":"1","type_name":"电影"}],"list":[]}`
		}
		t.Error(q)
		return ""
	})
	sel, err := p.selectSub(ctx, tvbox.Subscription{URL: "https://lists.example/root", Name: "我的", UserAgent: "Box"}, "")
	if err != nil || !sel.switched || len(sel.cfg.Sites) != 3 || sel.cfg.ActiveDepot != "https://lists.example/good" {
		t.Fatal(sel, err)
	}
	site := sel.cfg.Sites[0]
	page, err := p.browse(ctx, sel, vodPage{site: site, page: 1})
	if err != nil || len(page.categories) != 1 || tvbox.NewStore(p.dir).LoadState().ActiveSiteKey != "one" {
		t.Fatal(page, err)
	}
	for _, q := range []vodPage{{site: site, keyword: "片名", page: 1}, {site: site, category: "1", page: 1, filters: map[string]string{"year": "2026"}}} {
		result, err := p.browse(ctx, sel, q)
		if err != nil || !result.more || len(result.items) != 1 || result.items[0].ID != "7" {
			t.Fatal(result, err)
		}
	}
	detail, err := p.siteReader(site).Detail(ctx, site, "7")
	if err != nil || len(detail.Routes) != 2 {
		t.Fatal(detail, err)
	}
	var selected tvbox.Episode
	var selectedFlag string
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			vodEpisodes(detail, ui.NewSignal(false), ui.NewSignal(tvbox.PickDefaultRoute(detail.Routes, "")), func() {}, func(driveShare) {}, func(flag string, ep tvbox.Episode) { selectedFlag, selected = flag, ep })
		})
	}, 390, 844)
	defer tt.Close()
	if tt.Click("第一集") != nil || selectedFlag != "m3u8" || selected.URL != "https://cdn.example/b.m3u8" || tt.Click("线路一") != nil {
		t.Fatal(tt.Texts(), selected)
	}
	tt.Advance(time.Second)
	if tt.Click("正片") != nil || selectedFlag != "线路一" || selected.URL != "https://cdn.example/a.mp4" {
		t.Fatal(tt.Texts())
	}
	video, err := vodEpisode(ctx, site, selected, "https://site.example")
	if err != nil || video.live || video.media != selected.URL || video.headers["User-Agent"] != "Player" {
		t.Fatal(err, video)
	}
	sub := sel.sub
	sub.Name = "新名称"
	sel, err = p.selectSub(ctx, sub, "https://lists.example/backup")
	if err != nil || sel.sub.ID != sub.ID || sel.sub.Name != "新名称" || sel.switched {
		t.Fatal(sel, err)
	}
	st := tvbox.NewStore(p.dir).LoadState()
	if st.ActiveSiteKey != "" || st.ActiveDepotURL != "https://lists.example/backup" {
		t.Fatal(st)
	}
	sub.URL = "https://lists.example/bad"
	if _, err = p.selectSub(ctx, sub, ""); err == nil || tvbox.NewStore(p.dir).LoadState().Subscriptions[0].URL != sel.sub.URL {
		t.Fatal("failed edit changed state")
	}
}

func TestVODXMLAndProfiles(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string {
		if q := r.URL.Query(); q.Get("ids") != "" && q.Get("ac") != "videolist" {
			t.Error(q)
		}
		return `<rss><list><video><id>8</id><name>剧集</name><dl><dd flag="视频">第一集$https://cdn.example/a.mp4</dd></dl></video></list><class><ty id="1">剧集</ty></class></rss>`
	})
	ctx := t.Context()
	sel, err := p.selectSub(ctx, tvbox.Subscription{URL: "https://cms.example/xml"}, "")
	if err != nil || sel.cfg.Sites[0].Type != tvbox.SiteCMSXML {
		t.Fatal(sel, err)
	}
	site := sel.cfg.Sites[0]
	detail, err := p.siteReader(site).Detail(ctx, site, "8")
	if err != nil || len(detail.Routes) != 1 || detail.Routes[0].Episodes[0].Name != "第一集" {
		t.Fatal(detail, err)
	}
	if _, err = vodEpisode(ctx, site, tvbox.Episode{URL: "https://127.0.0.1/test"}, "https://site.example"); err == nil {
		t.Fatal("accepted private stream")
	}
}

func TestVODGuardSearchWithoutApproval(t *testing.T) {
	p := testVOD(t, func(*http.Request) string {
		return `{"spider":"https://cdn.example/a.jar","sites":[{"key":"test","name":"测试","type":3,"api":"csp_ExampleGuard","searchable":1}]}`
	})
	state := tvbox.State{Subscriptions: []tvbox.Subscription{{ID: "only", URL: "https://sub.example/tv"}}}
	r, err := p.search(t.Context(), state, "心诉")
	if err != nil || r.failed != 1 || r.missingGrant != 1 || !strings.Contains(r.summary(), "未匹配插件授权") {
		t.Fatal(r, err)
	}
}

func TestVODWallLocalSearch(t *testing.T) {
	for _, searchable := range []int{0, 1} {
		a := &app{router: ui.NewRouter("/browse")}
		m := &vodManager{task: mobileTask{a: a}}
		page := &vodPage{site: tvbox.Site{Type: tvbox.SiteSpider, Searchable: searchable}, page: 1,
			items: []tvbox.Vod{{ID: "msearch:###心诉###cover", Title: "心诉"}}}
		tt := newTestUI(t, func() {
			ui.Column().Children(func() {
				m.vodItems(page, ui.NewSignal(""), ui.NewSignal(false), func(vodPage) {
					t.Error("searched only the wall")
				}, func(tvbox.Vod) { t.Error("opened a placeholder as a film") })
			})
		}, 390, 844)
		defer tt.Close()
		if err := tt.Click("心诉"); err != nil || a.router.Path() != "/search" || a.vodNav.find(a.router.Query("local")).query != "心诉" {
			t.Fatal(err, a.router.Path(), tt.Texts())
		}
	}
}

func TestVODBrowseUI(t *testing.T) {
	site := tvbox.Site{Name: "站点", Key: "one", Type: tvbox.SiteCMSJSON, API: "https://cms.example/api", Searchable: 1}
	page := ui.NewSignal(&vodPage{site: site, page: 1, categories: []tvbox.Category{{ID: "1", Name: "电影", Filters: []tvbox.Filter{{Key: "year", Name: "年份", Options: []tvbox.FilterOption{{Name: "今年", Value: "2026"}}}}}}})
	query := ui.NewSignal("")
	var opened string
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			ui.Dynamic(func() {
				(&vodManager{}).vodItems(page.Get(), query, ui.NewSignal(false), func(next vodPage) {
					next.more = next.page < 2
					next.items = []tvbox.Vod{{ID: "8", Title: "示例影片"}}
					page.Set(&next)
				}, func(v tvbox.Vod) { opened = v.ID })
			})
		})
	}, 390, 844)
	defer tt.Close()
	for _, label := range []string{"电影", "今年", "下一页", "示例影片"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Advance(time.Second)
	}
	if opened != "8" || page.Peek().filters["year"] != "2026" || page.Peek().page != 2 {
		t.Fatal(page.Peek())
	}
	query.Set("示例")
	if err := tt.Click("搜索影片"); err != nil || page.Peek().keyword != "示例" || page.Peek().category != "" {
		t.Fatal(err, page.Peek())
	}
}

func TestVODBatchCancelDuringValidation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := testVOD(t, func(r *http.Request) string {
		if r.URL.Path == "/cancel" {
			cancel()
		}
		return vodDoc
	})
	sub, err := p.selectSub(t.Context(), tvbox.Subscription{URL: "https://list.example/old"}, "")
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.importText(ctx, "https://list.example/ok\nhttps://list.example/cancel", "")
	st := tvbox.NewStore(p.dir).LoadState()
	if !errors.Is(err, context.Canceled) || len(st.Subscriptions) != 1 || st.ActiveSubID != sub.sub.ID {
		t.Fatal(st, err)
	}
}

func TestVODCatalogSwitchUI(t *testing.T) {
	st := &tvbox.State{ActiveSiteKey: "a"}
	m := vodManager{task: mobileTask{busy: ui.NewSignal(false), status: ui.NewSignal("")}, state: ui.NewSignal(st), selection: ui.NewSignal[*vodSelection](nil)}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			ui.Dynamic(func() {
				if sel := m.selection.Get(); sel != nil {
					m.catalog(sel)
				} else {
					ui.Text("订阅列表")
				}
			})
		})
	}, 390, 844)
	defer tt.Close()
	for _, label := range []string{"甲", "乙"} {
		m.selection.Set(&vodSelection{sub: tvbox.Subscription{Name: label}, cfg: &tvbox.LoadedConfig{Sites: []tvbox.Site{{Name: label, Key: "a", Type: tvbox.SiteCMSJSON}}}})
		tt.Advance(time.Second)
		if !tt.HasText("上次使用 · "+label+" · CMS JSON") || tt.Click("返回订阅管理") != nil {
			t.Fatal(tt.Texts())
		}
		tt.Advance(time.Second)
		if !tt.HasText("订阅列表") {
			t.Fatal(tt.Texts())
		}
	}
}

func TestVODManageUI(t *testing.T) {
	st := tvbox.State{ActiveSubID: "a", Subscriptions: []tvbox.Subscription{{ID: "a", Name: "站点", URL: "https://list.example/test"}}}
	m := vodManager{task: mobileTask{busy: ui.NewSignal(false), status: ui.NewSignal("")}, state: ui.NewSignal(&st), report: ui.NewSignal[*vodReport](nil)}
	tt := newTestUI(t, func() { ui.Column().Children(m.controls) }, 390, 844)
	defer tt.Close()
	if !tt.HasText("当前 · 站点 · list.example") || tt.Click("编辑") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("保存并打开") || tt.Click("批量导入") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("开始导入") || !tt.HasText("选择 JSON / TXT 文件") {
		t.Fatal(tt.Texts())
	}
}
