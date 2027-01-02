package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func openVODFixture(t *testing.T, p vodProfile, doc string) *vodSelection {
	t.Helper()
	if out, err := p.importText(t.Context(), doc, "测试"); err != nil || out.added != 1 {
		t.Fatal(out, err)
	}
	sub := tvbox.NewStore(p.dir).LoadState().Subscriptions[0]
	sel, err := p.selectSub(t.Context(), sub, "")
	if err != nil {
		t.Fatal(err)
	}
	return sel
}

func TestAndroidSubscriptionJarWithoutPlan(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	c.direct.localJarSession = 1
	p := vodProfile{api: c}
	q := vodPage{site: tvbox.Site{Type: tvbox.SiteSpider, Key: "one", API: "csp_Demo", Jar: "https://cdn.example/demo.jar", Ext: "cfg"}}
	var calls int
	c.direct.runSpider = func(ctx context.Context, s phoneSpider, op, value, flag string) (string, error) {
		calls++
		if !s.localJar || s.SHA256 != "" || s.DevicePin || s.Spider != "Demo" || s.Ext != "cfg" ||
			ctx.Value(spiderSessionKey{}) != q.grant.Key || op != "search" || value != "心诉" {
			t.Fatalf("unexpected local request: %+v %s", s, op)
		}
		return `{"list":[{"vod_id":"4","vod_name":"心诉"}]}`, nil
	}
	r, err := p.reader(t.Context(), &q)
	if err != nil {
		t.Fatal(err)
	}
	hits, err := r.Search(t.Context(), q.site, "心诉", 1)
	if err != nil || len(hits.Items) != 1 || calls != 1 || c.direct.plan != nil {
		t.Fatal(hits, err, calls)
	}
	q.site.Ext = "changed"
	if _, err := p.reader(t.Context(), &q); !errors.Is(err, errVODChanged) {
		t.Fatal(err)
	}
	q.grant = nil
	q.site.Jar = "https://127.0.0.1/private.jar"
	if _, err := p.reader(t.Context(), &q); !errors.Is(err, errVODPlugin) {
		t.Fatal(err)
	}
}

func TestVODParserLimits(t *testing.T) {
	calls := 0
	p := testVOD(t, func(r *http.Request) string {
		calls++
		if r.URL.Host != "json.example" || r.URL.Query().Get("url") != "abc_7" {
			t.Fatal(r.URL)
		}
		if calls == 1 {
			return `{"url":"https://cdn.example/stream"}`
		}
		return `{"data":{"jx":1,"url":"https://video.example/another"}}`
	})
	sel := openVODFixture(t, p, `{"sites":[{"key":"one","type":1,"api":"https://cms.example/api","playUrl":"json:https://json.example/parse?url="}],"parses":[{"url":"https://other.example/parse","type":1,"ext":{"flag":["other"]}}]}`)
	play := func(input string) (*libraryPlayback, error) {
		return p.resolveEpisode(t.Context(), sel.cfg, vodPage{site: sel.cfg.Sites[0]}, "7", "line", tvbox.Episode{URL: input}, "https://site.example")
	}
	if v, err := play("abc_7"); err != nil || v.media != "https://cdn.example/stream" {
		t.Fatal(err, v)
	}
	for _, input := range []string{"abc_7", "https://127.0.0.1/blocked", "http://plain.example/video", "https://user:pass@video.example/page", "file:///path", "https://pan.quark.cn/s/abcdef123456"} {
		if _, err := play(input); !errors.Is(err, errVODParse) {
			t.Fatal(input, err)
		}
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestVODDepotPlugins(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/root":
			return `{"urls":[{"url":"./bad"},{"url":"./ok"}]}`
		case "/bad":
			return `{"sites":[{"type":3,"api":"csp_Unsafe","jar":"file:///bad.jar"},{"type":4,"api":"https://192.168.1.2/t4"}]}`
		case "/ok":
			return `{"spider":"./global.jar;md5;xxx","sites":[{"api":"com.github.catvod.spider.A"},{"type":3,"api":"csp_B","jar":"b.jar"},{"api":"./a.mjs"},{"type":3,"api":"dr2.js","ext":"rule.js"}],"parses":[{"type":1,"url":"./parse?url="}]}`
		}
		t.Fatal(r.URL)
		return ""
	})
	sel, err := p.selectSub(t.Context(), tvbox.Subscription{URL: "https://lists.example/root"}, "")
	if err != nil || !sel.switched || len(sel.cfg.Sites) != 4 || len(sel.cfg.Parses) != 1 {
		t.Fatal(sel, err)
	}
	s := sel.cfg.Sites
	if s[0].Jar != "https://lists.example/global.jar" || s[1].Jar != "https://lists.example/b.jar" || s[2].API != "https://lists.example/a.mjs" || s[2].Jar != "" || s[3].Ext != "https://lists.example/rule.js" || sel.cfg.Parses[0].URL != "https://lists.example/parse?url=" {
		t.Fatal(s, sel.cfg.Parses)
	}
	if _, err := p.browse(t.Context(), sel, vodPage{site: s[2]}); !errors.Is(err, errVODPlugin) {
		t.Fatal(err)
	}
}

func TestVODT4AndParser(t *testing.T) {
	ctx := t.Context()
	calls := 0
	p := testVOD(t, func(r *http.Request) string {
		calls++
		if r.URL.Host == "parse.example" {
			if r.URL.Query().Get("v") != "https://video.example/watch?a=1&b=2" || r.UserAgent() != "解析" || r.Header.Get("Referer") != "" {
				t.Error(r.URL, r.Header)
			}
			return `{"data":{"url":"https://cdn.example/index.m3u8","headers":{"Origin":"https://player.example","Cookie":"no"}}}`
		}
		q := r.URL.Query()
		if r.URL.Host != "t4.example" || q.Get("extend") != `{"id":"t"}` || r.UserAgent() != "Box" {
			t.Error(r.URL, r.Header)
		}
		switch {
		case q.Get("filter") == "true":
			return `{"class":[{"type_id":"1","type_name":"电影"}],"filters":{"1":[{"key":"genre","value":[{"n":"喜剧","v":"fun"}]}]}}`
		case q.Get("ac") == "detail" && q.Get("t") == "1" && q.Get("ext") == base64.RawURLEncoding.EncodeToString([]byte(`{"genre":"fun"}`)):
			return `{"pagecount":2,"list":[{"vod_id":5,"vod_name":"甲"}]}`
		case q.Get("wd") == "甲" && q.Get("pg") == "2" && q.Get("quick") == "false":
			return `{"data":{"list":[{"vod_id":5,"vod_name":"甲"}]}}`
		case q.Get("ids") == "5" && q.Get("ac") == "detail":
			return `{"list":[{"vod_id":5,"vod_name":"甲","vod_play_from":"line","vod_play_url":"第一集$abc+12"}]}`
		case q.Get("play") == "abc+12" && q.Get("flag") == "line":
			return `{"jx":1,"url":"https://video.example/watch?a=1&b=2","header":{"Referer":"https://ref.example"}}`
		}
		t.Error(q)
		return ""
	})
	sel := openVODFixture(t, p, `{"sites":[{"name":"四","type":4,"api":"https://t4.example/api","headers":{"User-Agent":"Box","Authorization":"bad"},"ext":{"id":"t"}}],"flags":["line"],"parses":[{"type":0,"url":"https://web.example/"},{"type":1,"url":"https://127.0.0.1/p"},{"type":1,"url":"https://other.example/p","ext":{"flag":["other"]}},{"type":1,"url":"https://parse.example/p?v={url}","ext":{"flag":["line"],"header":{"User-Agent":"解析","Cookie":"bad"}}}]}`)
	if calls != 0 || len(sel.cfg.Parses) != 2 || len(sel.cfg.Flags) != 1 || len(sel.cfg.Parses[1].Headers) != 1 {
		t.Fatal(calls, sel.cfg)
	}
	site := sel.cfg.Sites[0]
	home, err := p.browse(ctx, sel, vodPage{site: site})
	if err != nil || len(home.categories) != 1 || len(home.categories[0].Filters) != 1 {
		t.Fatal(home, err)
	}
	for _, q := range []vodPage{{site: site, category: "1", page: 1, filters: map[string]string{"genre": "fun"}}, {site: site, keyword: "甲", page: 2}} {
		got, err := p.browse(ctx, sel, q)
		if err != nil || len(got.items) != 1 || got.items[0].ID != "5" {
			t.Fatal(err, got)
		}
	}
	d, err := p.siteReader(site).Detail(ctx, site, "5")
	if err != nil || len(d.Routes) != 1 {
		t.Fatal(d, err)
	}
	r := d.Routes[0]
	v, err := p.resolveEpisode(ctx, sel.cfg, *home, d.Vod.ID, r.Flag, r.Episodes[0], "https://site.example")
	if err != nil || v.media != "https://cdn.example/index.m3u8" || v.headers["Referer"] != "https://ref.example" || v.headers["Origin"] == "" || v.headers["Cookie"] != "" || calls != 6 {
		t.Fatal(err, v, calls)
	}
}

func TestVODT4LongExtend(t *testing.T) {
	p := testVOD(t, nil)
	ext := strings.Repeat("x", 1001)
	p.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != "https://t4.example/api" || r.FormValue("extend") != ext || r.FormValue("filter") != "true" {
			t.Error(r.URL, r.Method)
		}
		resp := updateResponse(200, `{"list":[]}`)
		resp.Request = r
		return resp, nil
	})
	s := tvbox.Site{Type: tvbox.SiteT4, API: "https://t4.example/api", Ext: ext}
	if _, err := p.siteReader(s).Home(t.Context(), s); err != nil {
		t.Fatal(err)
	}
	cms := s
	cms.Type = tvbox.SiteCMSJSON
	if _, err := p.siteReader(cms).Home(t.Context(), s); err == nil {
		t.Fatal("CMS accepted a form POST")
	}
}

func TestVODPluginAuthorization(t *testing.T) {
	ctx := t.Context()
	p := testVOD(t, func(r *http.Request) string {
		if r.URL.Host != "trusted.example" {
			t.Fatal(r.URL)
		}
		return `{"url":"https://cdn.example/ok.mp4"}`
	})
	c := newAPIClient("https://site.example", "test")
	p.api = c
	c.direct = newDirectCatalog()
	source := cmsSite{Key: "tb_jar_12345678901234567890", Plugin: &phoneSpider{SiteKey: "box", Spider: "Example", Jar: "https://p.example/j.jar", Ext: "init", SHA256: strings.Repeat("a", 64)}, Parses: []boxParse{{Type: 1, URL: "https://trusted.example/p"}}}
	calls := 0
	c.direct.runSpider = func(ctx context.Context, sp phoneSpider, op, value, flag string) (string, error) {
		calls++
		if sp.SHA256 != strings.Repeat("a", 64) {
			t.Fatal(sp)
		}
		switch op {
		case "home":
			return `{"class":[{"type_id":"a","type_name":"动漫"}]}`, nil
		case "homeVod":
			return `[{"vod_id":"7","vod_name":"动画","vod_play_from":"backup","vod_play_url":"第一集$home"}]`, nil
		case "category":
			if flag != "2\n{}" || value != "a" {
				t.Fatal(value, flag)
			}
			return `{"list":[]}`, nil
		case "detail":
			return `{"data":{"vod_id":"7","vod_name":"动画","vod_play_from":"foo$$$bar","vod_play_url":"第一集$$ep#第二集$key$part$$$第一集$other"}}`, nil
		case "play":
			if value != "$ep" || flag != "foo" || ctx.Value(spiderDetailIDKey{}) != "7" {
				t.Fatal(value, flag)
			}
			return `{"url":"https://video.example/page","parse":1}`, nil
		}
		t.Fatal(op)
		return "", errSpider
	}
	if c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{source}}) == nil {
		t.Fatal("no grant")
	}
	sel := openVODFixture(t, p, `{"spider":"https://p.example/j.jar;md5;test","sites":[{"key":"box","type":3,"api":"csp_Example","ext":"init"}],"parses":[{"type":1,"url":"https://untrusted.example/p"}]}`)
	site := sel.cfg.Sites[0]
	bad := site
	bad.Ext = "spoofed"
	if _, err := p.browse(ctx, sel, vodPage{site: bad}); !errors.Is(err, errVODPlugin) || calls != 0 {
		t.Fatal(err, calls)
	}
	home, err := p.browse(ctx, sel, vodPage{site: site})
	if err != nil || len(home.items) != 1 || len(home.categories) != 1 {
		t.Fatal(home, err)
	}
	if routes := home.inline["7"]; len(routes) != 1 || len(routes[0].Episodes) != 1 || routes[0].Episodes[0].URL != "home" {
		t.Error("lost home episodes", routes)
	}
	reader, err := p.reader(ctx, home)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Category(ctx, site, "a", 2, nil); err != nil {
		t.Fatal(err)
	}
	d, err := reader.Detail(ctx, site, "7")
	if err != nil || len(d.Routes) != 2 || len(d.Routes[0].Episodes) != 2 || d.Routes[0].Episodes[1].URL != "key$part" {
		t.Fatal(d, err)
	}
	r := d.Routes[0]
	play := func() error {
		_, err := p.resolveEpisode(ctx, sel.cfg, *home, d.Vod.ID, r.Flag, r.Episodes[0], c.base)
		return err
	}
	if err := play(); err != nil || calls != 5 {
		t.Fatal(err, calls)
	}
	t.Run("native stream belongs to this authorized play request", func(t *testing.T) {
		const local = "http://127.0.0.1:41234/c7699172-0ee5-4e09-a57f-c25f3ecaffa4/media.mp4"
		original := c.direct.runSpider
		defer func() {
			c.direct.runSpider = original
			relayRoots.Lock()
			defer relayRoots.Unlock()
			for i, raw := range relayRoots.urls {
				if raw == local {
					relayRoots.urls[i] = ""
				}
			}
		}()
		native := true
		c.direct.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
			if native {
				*ctx.Value(spiderMediaKey{}).(*string) = local
				return `{"url":"proxy://do=video","parse":1}`, nil
			}
			return `{"url":"` + local + `"}`, nil
		}
		v, err := p.resolveEpisode(ctx, sel.cfg, *home, d.Vod.ID, r.Flag, r.Episodes[0], c.base)
		if err != nil || v.media != local || len(v.headers) != 0 || externalVODAllowed(v, c.base) || platformMediaURLProblem(v.media, c.base) != "" {
			t.Fatal(v, err)
		}
		native = false
		if err := play(); err == nil {
			t.Fatal("plugin JSON reused an unrelated registered local stream")
		}
	})
	changed := *source.Plugin
	changed.SHA256 = strings.Repeat("b", 64)
	source.Plugin = &changed
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{source}})
	if err := play(); !errors.Is(err, errVODChanged) || calls != 5 {
		t.Fatal(err, calls)
	}
	c.installPlanLocked(cmsPlan{Version: 2})
	if err := play(); !errors.Is(err, errVODPlugin) {
		t.Fatal(err)
	}
}

func TestVODScriptEngines(t *testing.T) {
	const js = `export default {search(w,q,p){return [{vod_id:String(p),vod_name:w}]},detail(id){return {vod_id:id,vod_name:'剧',vod_play_from:'hls',vod_play_url:'正片$ep'}},play(flag,v){return {url:'https://cdn.example/'+flag+'/'+v+'.mp4'}}}`
	const drpy = `var rule={title:'剧',host:'https://feed.example',class_name:'剧',class_url:'1',searchUrl:'/search/**/fypage',搜索:'json:$.rows[*];name;pic;note;id',detailUrl:'/d/fyid',二级:'*',lazy:function(input){return {url:input+'.mp4'}}}`
	for _, kind := range []string{"js", "drpy"} {
		t.Run(kind, func(t *testing.T) {
			ctx := t.Context()
			script, want := js, "https://cdn.example/hls/ep.mp4"
			if kind == "drpy" {
				script, want = drpy, "https://feed.example/d/2.mp4"
			}
			site := cmsSite{Key: "tb_" + kind + "_12345678901234567890", Plugin: &phoneSpider{SiteKey: kind, Engine: kind, Spider: kind, Jar: "https://plugin.example/rule.js", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(script))), Hosts: []string{"feed.example"}}}
			p := testVOD(t, func(r *http.Request) string { t.Fatal(r.URL); return "" })
			c := newAPIClient("https://site.example", "test")
			c.direct = newDesktopCatalog()
			p.api = c
			c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
			c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
				switch r.URL.String() {
				case site.Plugin.Jar:
					return updateResponse(200, script), nil
				case "https://feed.example/search/abc/2":
					return updateResponse(200, `{"rows":[{"name":"abc","id":2}]}`), nil
				}
				t.Error(r.URL)
				return nil, errCMS
			})
			sel := openVODFixture(t, p, `{"spider":"https://p.example/unused.jar","sites":[{"key":"js","type":3,"api":"https://plugin.example/rule.js"},{"key":"drpy","type":3,"api":"https://interpreter.example/drpy2.min.js","ext":"https://plugin.example/rule.js"}]}`)
			if len(sel.cfg.Sites) != 2 {
				t.Fatal(sel.cfg)
			}
			s := sel.cfg.Sites[0]
			if kind == "drpy" {
				s = sel.cfg.Sites[1]
			}
			if vodSiteLabel(s) != strings.ToUpper(kind) || s.Jar != "" {
				t.Fatal(s)
			}
			page, err := p.browse(ctx, sel, vodPage{site: s, keyword: "abc", page: 2})
			if err != nil || len(page.items) != 1 || (kind == "js" && page.items[0].ID != "2") {
				t.Fatal(page, err)
			}
			reader, err := p.reader(ctx, page)
			if err != nil {
				t.Fatal(err)
			}
			d, err := reader.Detail(ctx, s, page.items[0].ID)
			if err != nil || len(d.Routes) != 1 {
				t.Fatal(err, d)
			}
			r := d.Routes[0]
			v, err := p.resolveEpisode(ctx, sel.cfg, *page, d.Vod.ID, r.Flag, r.Episodes[0], c.base)
			if err != nil || v.media != want {
				t.Fatal(err, v)
			}
		})
	}
}
