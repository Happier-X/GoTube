package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func desktopRuleFixture(t *testing.T, rule string) (*apiClient, *cmsPlan, cmsSite) {
	t.Helper()
	d := newDesktopCatalog()
	s := cmsSite{Key: "tb_drpy_0123456789abcdefabcd", Name: "示例", Plugin: &phoneSpider{Engine: "drpy", Spider: "drpy", Jar: "https://plugin.example/source.js", Hosts: []string{"feed.example"}, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(rule)))}}
	c := newAPIClient("https://site.example", "secret")
	c.direct = d
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{s}})
	if p == nil || p.site(s.Key) == nil {
		t.Fatal("missing approved DRPY rule")
	}
	return c, p, s
}

func TestDesktopRule(t *testing.T) {
	const rule = `var rule = {title:"示例",host:"https://feed.example",class_name:"电影",class_url:"1",
 class_parse:".menu;Text;href;/cat/(.+)",homeUrl:"/",推荐:"*",一级:"a.card;Text;img&&src;;href",
 url:"/browse/fyclass/fypage?fyfilter",filter_url:"year={{fl.year}}",
 searchUrl:"/search?q=**",搜索:"json:$.data.rows[*];name;pic;note;id",detailUrl:"/d/fyid",
 二级:{tabs:".tab",lists:".group:eq(#id)&&a",content:"p&&Text"},
 lazy:function(input){return {url:input+".mp4"}}
 }`
	c, p, s := desktopRuleFixture(t, rule)
	d := c.direct
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case s.Plugin.Jar:
			return updateResponse(200, rule), nil
		case "https://feed.example/", "https://feed.example/browse/1/2?year=2026":
			return updateResponse(200, `<a class="menu" href="/cat/2">综艺</a><a class="card" href="/d/5"><img src="/poster">电影</a>`), nil
		case "https://feed.example/search?q=abc":
			return updateResponse(200, `{"data":{"rows":[{"name":"电影","id":5,"year":2026}]}}`), nil
		case "https://feed.example/d/5":
			return updateResponse(200, `<p>简介</p><b class="tab">主线</b><div class="group"><a href="/v">第一集</a></div>`), nil
		default:
			return nil, fmt.Errorf("unexpected request: %s", r.URL)
		}
	})
	check := func(op, v, f, want string) {
		t.Helper()
		data, err := d.runManagedScript(t.Context(), p, s, op, v, f)
		if err != nil || !strings.Contains(data, want) {
			t.Fatalf("%s: %v %s", op, err, data)
		}
	}
	check("home", "", "", "综艺")
	check("homeVod", "", "", "https://feed.example/poster")
	check("category", "1", "2\n{\"year\":\"2026\"}", "https://feed.example/d/5")
	hits, err := d.spiderList(t.Context(), s, p, "wd", "abc")
	if err != nil || len(hits) != 1 || hits[0].Year != "2026" {
		t.Fatal(hits, err)
	}
	details, err := d.spiderList(t.Context(), s, p, "ids", hits[0].ID)
	if err != nil || len(details) != 1 || len(details[0].spiderEpisodes) != 1 {
		t.Fatal("detail", details, err)
	}
	choices, err := c.spiderChoices(t.Context(), p, s, details[0].spiderEpisodes[0])
	if err != nil || len(choices) != 1 || choices[0].url != "https://feed.example/v.mp4" {
		t.Fatal("play", choices, err)
	}
}

func TestDesktopRuleDetailFields(t *testing.T) {
	const rule = `var rule={host:"https://feed.example",searchUrl:"/search",
	二级:{title:"h2&&Text||h1&&Text;em&&Text",desc:".note&&Text;.meta:eq(0)&&Text;.meta:eq(1)&&Text;.meta:eq(-2)&&Text;.meta:eq(-1)&&Text",
	img:"img&&data-src||img&&src",content:"p&&Text",tabs:"b",tab_text:"data-name||Text",tab_rename:{"高清":"主线"},
	lists:".line-#idv&&a",list_text:"i&&Text||title",list_url:"data-play||href"}}`
	const html = `<h1>正片</h1><em>剧情</em><img src="art.jpg"><p>简介</p><div class="note">更新</div>
	<span class="meta">2026</span><i></i><span class="meta">中国</span>
	<span class="meta">甲</span><span class="meta">乙</span>
	<b data-name="高清">默认</b><b>备用</b><b>bad, a</b>
	<div class="line-备用"><a data-play="../backup" title="备用集"></a></div>
	<div class="line-高清"><a href="one"><i>第一集</i></a><a href="two"></a></div>`
	const id = `["https://feed.example/shows/detail","简称","图"]`
	check := func(rule string) map[string]string {
		t.Helper()
		c, p, s := desktopRuleFixture(t, rule)
		c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			switch r.URL.String() {
			case s.Plugin.Jar:
				return updateResponse(200, rule), nil
			case "https://feed.example/shows/detail":
				return updateResponse(200, html), nil
			}
			return nil, fmt.Errorf("unexpected request: %s", r.URL)
		})
		raw, err := c.direct.runManagedScript(t.Context(), p, s, "detail", id, "")
		var detail struct{ List []map[string]string }
		if err != nil || json.Unmarshal([]byte(raw), &detail) != nil || len(detail.List) != 1 {
			t.Fatalf("detail: %v %s", err, raw)
		}
		return detail.List[0]
	}
	row := check(rule)
	for field, want := range map[string]string{
		"vod_name": "正片", "type_name": "剧情", "vod_pic": "https://feed.example/shows/art.jpg",
		"vod_content": "简介", "vod_remarks": "更新", "vod_year": "2026", "vod_area": "中国",
		"vod_actor": "甲", "vod_director": "乙", "vod_play_from": "主线$$$备用",
		"vod_play_url": "第一集$https://feed.example/shows/one#$https://feed.example/shows/two$$$备用集$https://feed.example/backup",
	} {
		if row[field] != want {
			t.Errorf("%s got %q want %q", field, row[field], want)
		}
	}
	indexed := strings.NewReplacer(".line-#idv", "div[class^=line-]:eq(#id)", ".note&&Text;.meta:eq(0)&&Text;", ";;").Replace(rule)
	row = check(indexed)
	if row["vod_year"] != "" || row["vod_area"] != "中国" || !strings.HasPrefix(row["vod_play_url"], "备用集$") {
		t.Fatal(row)
	}
}

func TestDesktopRuleGroupsFiltersAndRoutes(t *testing.T) {
	const rule = `var rule = {
 host:"https://feed.example",class_name:"电影&广告",class_url:"1&0",
 class_parse:".menu;Text;href;/cat/(.+)",class_exclude:"广告|活动",
 double:true,推荐:"section;a;*;*;*;*",一级:"a.card;Text;img&&src;title;href",
 searchUrl:"/find/**",搜索:"a.hit;*;*;*;*",
 url:"/browse/fyclass/fypage?fyfilter",filter_url:"y={{fl.year or 'all'}}&area={{fl.area}}",
 filter_def:{"1":{year:"2024",area:"A&B"}},
 tab_remove:["广告"],tab_exclude:"预告",tab_order:["备用"],tab_rename:{"高清":"主线"},
 二级:{title:"h1&&Text;em&&Text",img:"img&&src",tabs:"b",lists:".group:eq(#id)&&a",tab_order:["高清"]},
 lazy:function(input,flag){return {url:input+".mp4"}}
}`
	c, p, s := desktopRuleFixture(t, rule)
	d := c.direct
	const card = `<a class="card hit" title="更新" href="/d/1"><img src="/cover">甲</a>`
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case s.Plugin.Jar:
			return updateResponse(200, rule), nil
		case "https://feed.example/":
			return updateResponse(200, `<a class="menu" href="/cat/3">活动</a><a class="menu" href="/cat/2">剧集</a>`+
				`<section>`+card+`</section><section>`+strings.Repeat(`<a href="/d/2">乙</a>`, 101)+`</section>`), nil
		case "https://feed.example/browse/1/1?y=2024&area=A%26B",
			"https://feed.example/browse/1/2?y=all&area=CN",
			"https://feed.example/browse/1/3?y=2026&area=A%26B", "https://feed.example/find/abc":
			return updateResponse(200, card), nil
		case "https://feed.example/d/1":
			return updateResponse(200, `<h1>完整片名</h1><em>喜剧</em><img src="poster">
<b>预告</b><b>备用</b><b>广告</b><b>高清</b><b>标清</b>
<div class="group"><a href="/trailer">预告</a></div>
<div class="group"><a href="/alt">备</a></div>
<div class="group"><a href="/ad">广告</a></div>
<div class="group"><a href="/bad#part">无效</a><a href="/hd">第一集</a></div>
<div class="group"><a href="/sd">标</a></div>`), nil
		}
		return nil, fmt.Errorf("unexpected request: %s", r.URL)
	})
	call := func(op, value, flag string) []map[string]string {
		t.Helper()
		raw, err := d.runManagedScript(t.Context(), p, s, op, value, flag)
		var out struct {
			Class []map[string]string
			List  []map[string]string
		}
		if err != nil || json.Unmarshal([]byte(raw), &out) != nil {
			t.Fatalf("%s: %v %s", op, err, raw)
		}
		if op == "home" {
			return out.Class
		}
		return out.List
	}
	if cats := call("home", "", ""); len(cats) != 2 || cats[0]["type_name"] != "电影" || cats[1]["type_name"] != "剧集" {
		t.Fatal(cats)
	}
	rec := call("homeVod", "", "")
	if len(rec) != 100 || rec[0]["vod_name"] != "甲" || rec[1]["vod_name"] != "乙" || rec[0]["vod_pic"] != "https://feed.example/cover" {
		t.Fatalf("unexpected grouped recommendations: %d", len(rec))
	}
	for _, flag := range []string{"1\n{}", "2\n" + `{"year":"","area":"CN"}`, "3\n" + `{"year":"2026"}`} {
		if items := call("category", "1", flag); len(items) != 1 || items[0]["vod_id"] != rec[0]["vod_id"] {
			t.Fatal(flag, items)
		}
	}
	hits := call("search", "abc", "1")
	if len(hits) != 1 || hits[0]["vod_remarks"] != "更新" || hits[0]["vod_id"] != rec[0]["vod_id"] {
		t.Fatal(hits)
	}
	id := hits[0]["vod_id"]
	rows := call("detail", id, "")
	if len(rows) != 1 || rows[0]["vod_name"] != "完整片名" || rows[0]["type_name"] != "喜剧" ||
		rows[0]["vod_pic"] != "https://feed.example/d/poster" || rows[0]["vod_play_from"] != "主线$$$备用$$$标清" ||
		rows[0]["vod_play_url"] != "第一集$https://feed.example/hd$$$备$https://feed.example/alt$$$标$https://feed.example/sd" {
		t.Fatal(rows)
	}
	details, err := d.spiderList(t.Context(), s, p, "ids", id)
	if err != nil || len(details) != 1 || len(details[0].spiderEpisodes) == 0 {
		t.Fatal(details, err)
	}
	choices, err := c.spiderChoices(t.Context(), p, s, details[0].spiderEpisodes[0])
	if err != nil || len(choices) == 0 || choices[0].url != "https://feed.example/hd.mp4" {
		t.Fatal(choices, err)
	}
}
