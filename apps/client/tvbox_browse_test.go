package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestOnlineSubtitlesScoped(t *testing.T) {
	client := newCMSHTTP()
	client.Transport = subLookupTransport{updateRoundTrip(func(r *http.Request) (response *http.Response, err error) {
		defer func() { response.Request = r }()
		if r.URL.Host != "subf2m.co" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected subtitle endpoint or credentials")
		}
		switch r.URL.Path {
		case "/subtitles/searchbytitle":
			return updateResponse(200, `<div class="title"> <a href="/subtitles/fight-club">Fight Club  (1999) </a> </div>`), nil
		case "/subtitles/fight-club/chinese-bg-code":
			return updateResponse(200, `<li class='item '><ul class='scrolllist'><li>Fight Club</li></ul><a class='download icon-download' href='/subtitles/fight-club/chinese-bg-code/100'></a></li>`), nil
		}
		return updateResponse(200, ""), nil
	})}
	for _, url := range []string{"http://subf2m.co/", "https://subf2m.co.example/", "https://user@every.film/"} {
		if _, err := client.Get(url); err == nil {
			t.Fatal("unexpected request", url)
		}
	}
	matches, err := tvbox.ManagedSubtitles(t.Context(), client, tvbox.OnlineSubQuery{Title: "Fight Club", Year: "1999", IMDbID: "tt0137523"})
	if err != nil || len(subtitleTracks(matches)) != 1 {
		t.Fatal(matches, err)
	}
}

func TestBoxHomeAndCategory(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	site := cmsSite{Key: "tb_cms_0123456789abcdefabcd", Name: "片库", API: "https://feed.example/api.php/provide/vod"}
	install := func(s cmsSite) {
		c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{s}, Blocked: []string{"隐藏"}})
	}
	install(site)
	calls := 0
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if q.Get("ac") == "list" {
			return updateResponse(200, `{"class":[{"type_id":5,"type_name":"电影"},{"type_id":6,"type_name":"隐藏"}],"filters":{"5":[{"key":"year","name":"年份","value":[{"n":"今年","v":"2026"}]}]}}`), nil
		}
		if q.Get("year") != "2026" || q.Get("ac") != "detail" || q.Get("pg") != "2" || q.Get("t") != "5" || q.Has("ids") {
			t.Fatal(q)
		}
		return updateResponse(200, `{"pagecount":3,"list":[{"vod_id":"7","vod_name":"电影甲"},{"vod_id":"8","vod_name":"乙","type_name":"隐藏"}]}`), nil
	})
	q := boxQuery{key: site.Key, page: 1}
	home, err := c.boxShelf(t.Context(), q, nil)
	if err != nil || len(home.categories) != 1 || len(home.categories[0].Filters) != 1 {
		t.Fatal(home, err)
	}
	q.category = "5"
	q.filters = map[string]string{"year": "2026", "ids": "other"}
	q.page = 2
	page, err := c.boxShelf(t.Context(), q, home)
	if err != nil || len(page.items) != 1 || page.items[0].ID != "7" || page.pages != 3 {
		t.Fatal(page, err)
	}
	site.API = "https://other.example/api.php/provide/vod"
	install(site)
	if _, err := c.boxShelf(t.Context(), q, page); err == nil || calls != 2 {
		t.Fatal("stale category submitted")
	}
}

func TestBoxModuleBrowse(t *testing.T) {
	const source = `export default {
   home:()=>({class:[{type_id:"film",type_name:"电影"}]}),
   homeVod:()=>({list:[{vod_id:"msearch:###title",vod_name:"推荐"}]}),
   category:(id,pg,filter,extra)=>({list:[{vod_id:"2",vod_name:id+pg+extra.area},{vod_id:"nested",vod_name:"续集",vod_tag:"folder"}]})
 }`
	c := newAPIClient("https://site.example", "test")
	d := newDesktopCatalog()
	c.direct = d
	site := cmsSite{Key: "tb_js_0123456789abcdefabcd", Plugin: &phoneSpider{Engine: "js", Spider: "js", Jar: "https://feed.example/source.js", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source)))}}
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	d.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op != "module" {
			t.Fatal(op)
		}
		return source, nil
	}
	q := boxQuery{key: site.Key, page: 1}
	home, err := c.boxShelf(t.Context(), q, nil)
	if err != nil || len(home.items) != 1 || home.items[0].Title != "推荐" || !home.wall[0] || len(home.categories) != 1 {
		t.Fatal(home, err)
	}
	q.category = "film"
	q.filters = map[string]string{"area": "中国"}
	page, err := c.boxShelf(t.Context(), q, home)
	if err != nil || len(page.items) != 1 || page.items[0].Title != "film1中国" {
		t.Fatal(page, err)
	}
	q.category = "nested"
	child, err := c.boxShelf(t.Context(), q, page)
	if err != nil || len(child.parents) != 1 || len(child.folders) != 0 || child.items[0].Title != "nested1中国" {
		t.Fatal(child, err)
	}
	back, err := c.boxShelf(t.Context(), child.parents[0], child)
	if err != nil || len(back.parents) != 0 || back.items[0].Title != "film1中国" {
		t.Fatal(back, err)
	}
}

func TestBoxRemoteShelf(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/api/source-search/sources":
			return updateResponse(200, `{"sources":[{"key":"remote","name":"服务端"}]}`), nil
		case "/api/source-search/categories":
			return updateResponse(200, `{"categories":[{"id":"7","name":"电影"}]}`), nil
		case "/api/source-search/videos":
			if r.URL.Query().Get("categoryId") != "7" || r.URL.Query().Get("source") != "remote" {
				t.Fatal(r.URL)
			}
			return updateResponse(200, `{"results":[{"id":"ok","title":"电影","source":"remote"},{"id":"bad","title":"串源","source":"other"}],"pageCount":4}`), nil
		}
		t.Fatal(r.URL)
		return nil, errCMS
	})
	list, err := c.boxShelf(t.Context(), boxQuery{}, nil)
	if err != nil || !list.remote["remote"] {
		t.Fatal(list, err)
	}
	q := boxQuery{key: "remote", page: 1}
	home, err := c.boxShelf(t.Context(), q, list)
	if err != nil || len(home.categories) != 1 {
		t.Fatal(home, err)
	}
	q.category = "7"
	page, err := c.boxShelf(t.Context(), q, home)
	if err != nil || len(page.items) != 1 || page.items[0].ID != "ok" || page.pages != 4 {
		t.Fatal(page, err)
	}
}
