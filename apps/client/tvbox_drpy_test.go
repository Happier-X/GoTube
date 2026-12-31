package main

import (
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestDesktopRule(t *testing.T) {
	const rule = `var rule = {title:"示例",host:"https://feed.example",class_name:"电影",class_url:"1",
 class_parse:".menu;Text;href;/cat/(.+)",homeUrl:"/",推荐:"*",一级:"a.card;Text;img&&src;;href",
 url:"/browse/fyclass/fypage?fyfilter",filter_url:"year={{fl.year}}",
 searchUrl:"/search?q=**",搜索:"json:$.data.rows[*];name;pic;note;id",detailUrl:"/d/fyid",
 二级:{tabs:".tab",lists:".group:eq(#id)&&a",content:"p&&Text"},
 lazy:function(input){return {url:input+".mp4"}}
 }`
	d := newDesktopCatalog()
	s := cmsSite{Key: "tb_drpy_0123456789abcdefabcd", Name: "示例", Plugin: &phoneSpider{Engine: "drpy", Spider: "drpy", Jar: "https://plugin.example/source.js", Hosts: []string{"feed.example"}, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(rule)))}}
	c := newAPIClient("https://site.example", "secret")
	c.direct = d
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{s}})
	if p == nil || p.site(s.Key) == nil {
		t.Fatal("missing approved DRPY rule")
	}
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
