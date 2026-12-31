package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestPrivateDriveURI(t *testing.T) {
	const id = "c40380ad-bb00-4fe7-910b-621aa1cac37c"
	const base = "content://com.moontvplus.phone.gotube.drive/"
	if !validDriveStream(base+id) || !validDriveStream("content://com.moontvplus.mygo.preview.gotube.drive/"+id) {
		t.Fatal("signed-in provider rejected")
	}
	for _, raw := range []string{"content://evil.gotube.drive/" + id, base + id + "?url=x", base + id + "#token", base + "../" + id, base + "video", "https://drive.example/" + id} {
		if validDriveStream(raw) {
			t.Fatal("unexpected URI", raw)
		}
	}
}

func TestCastMediaScope(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://cdn.example/film.m3u8":            true,
		"https://site.example/film.mp4":            false,
		"https://SITE.example./film.mp4":           false,
		"https://cdn.example/api/proxy?url=secret": false,
		"http://127.0.0.1:12345/relay":             false,
		"https://192.168.1.1/film.mp4":             false,
		"https://user:pass@cdn.example/film.mp4":   false,
	} {
		if castMedia(raw, "https://site.example") != want {
			t.Errorf("unexpected cast permission for %s", raw)
		}
	}
}

func TestJARSessionScope(t *testing.T) {
	a, b := scanSite("a", "a"), scanSite("b", "a")
	c := newAPIClient("https://site.example", "signed-in")
	d := newDirectCatalog()
	c.direct = d
	d.runSpider = func(ctx context.Context, _ phoneSpider, _, _, _ string) (string, error) {
		return ctx.Value(spiderSessionKey{}).(string), nil
	}
	install := func() *cmsPlan {
		return c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{a, b}})
	}
	p := install()
	call := func(site cmsSite, op string) string {
		t.Helper()
		key, err := d.invokeSpider(t.Context(), p, site, op, "id", "line")
		if err != nil || key == "" {
			t.Fatal(key, err)
		}
		return key
	}
	session := call(a, "search")
	if call(a, "detail") != session || call(a, "play") != session || call(b, "search") == session {
		t.Fatal("provider session crossed sites or changed between operations")
	}
	old := p
	p = install()
	if call(a, "search") == session {
		t.Fatal("stale session after plan replacement")
	}
	if _, err := d.invokeSpider(t.Context(), old, a, "play", "id", "line"); err == nil {
		t.Fatal("obsolete plan reached provider")
	}
}

func TestDesktopTVBox(t *testing.T) {
	const source = `export default {
  search:async word=>({list:[{vod_id:"7",vod_name:word}]}),
  detail:id=>({list:[{vod_id:id,vod_name:"剧",vod_play_url:"1$token"}]}),
  play:(flag,id)=>({parse:0,url:"https://cdn.example/"+id+".mp4"})
 }`
	c := newAPIClient("https://site.example", "private")
	d := newDesktopCatalog()
	c.direct = d
	site := cmsSite{Key: "tb_js_0123456789abcdefabcd", Name: "JS", Plugin: &phoneSpider{Engine: "js", Spider: "js", Jar: "https://plugin.example/site.js", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source)))}}
	jar := scanSite("a", "a")
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site, jar}})
	if p == nil || p.site(jar.Key) != nil || p.site(site.Key) == nil || c.devicePinsEnabled() {
		t.Fatal("bad desktop plan")
	}
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != site.Plugin.Jar || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected script request", r.URL)
		}
		return updateResponse(200, source), nil
	})
	hits, err := d.lookup(t.Context(), p, site, "wd", "剧", false)
	if err != nil || len(hits) != 1 {
		t.Fatal(err, hits)
	}
	info, err := c.detail(t.Context(), site.Key, hits[0].ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.resolveTVBoxEpisode(t.Context(), &info, 0); err != nil || info.Episodes[0] != "https://cdn.example/token.mp4" {
		t.Fatal(err, info.Episodes)
	}
	site.Plugin.SHA256 = strings.Repeat("0", 64)
	if _, err = d.loadScript(t.Context(), p, site); err != spiderIssue("digest") {
		t.Fatal("changed module accepted", err)
	}
}

func TestMyTVSourceChange(t *testing.T) {
	const legacy = `module.exports={search:function(w){return {list:[{vod_id:'42',vod_name:w}]}}}`
	c := newAPIClient("https://site.example", "signed-in")
	d := newDesktopCatalog()
	c.direct = d
	s := cmsSite{Key: "tb_js_0123456789abcdefabcd", Plugin: &phoneSpider{Engine: "js", Spider: "js", Jar: "https://plugin.example/mod.js", SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(legacy)))}}
	d.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) { return updateResponse(200, legacy), nil })
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{s}})
	got, err := d.spiderList(t.Context(), s, p, "wd", "剧")
	if err != nil || len(got) != 1 || got[0].ID != "42" || len(d.scripts) != 1 {
		t.Fatal(err, got)
	}
	c.installPlanLocked(cmsPlan{Version: 2})
	if _, err := d.invokeSpider(t.Context(), p, s, "search", "剧", ""); err == nil || len(d.scripts) != 0 {
		t.Fatal("retained a revoked script")
	}
}

func TestMyTVCMSLookup(t *testing.T) {
	d := newDirectCatalog()
	s := cmsSite{Key: "tb_cms_0123456789abcdefabcd", API: "https://feed.example/api.php/provide/vod"}
	p := &cmsPlan{Version: 1, Sources: []cmsSite{s}}
	d.plan = p
	var calls int
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		if q.Get("wd") == "剧" && q.Get("ac") == "detail" {
			return updateResponse(200, `{"list":[]}`), nil
		}
		if q.Get("ids") == "2" {
			return updateResponse(200, `{"list":[{"vod_id":3,"vod_name":"错片","vod_play_url":"1$https://media.example/wrong.mp4"},{"vod_id":2,"vod_name":"剧","vod_play_url":"1$https://media.example/correct.mp4"}]}`), nil
		}
		if q.Get("ac") != "" || q.Get("wd") != "剧" {
			t.Error("unexpected query", q)
		}
		return updateResponse(200, `{"list":[{"vod_id":2,"vod_name":"剧","vod_douban_id":125,"vod_class":"剧情"}]}`), nil
	})
	got, err := d.fetch(t.Context(), s, p, "wd", "剧")
	if err != nil || len(got) != 1 || got[0].DoubanID != 125 || got[0].Class != "剧情" || calls != 2 {
		t.Fatal(err, got, calls)
	}
	got, err = d.fetch(t.Context(), s, p, "ids", "2")
	if err != nil || len(got) != 1 || got[0].Episodes[0] != "https://media.example/correct.mp4" || calls != 3 {
		t.Fatal(err, got, calls)
	}
}

func TestMyTVSubtitleTracks(t *testing.T) {
	reply, ok := decodePlayback([]byte(`{"data":{"url":"https://cdn.example/play.mp4","subs":[{"name":"private","url":"https://127.0.0.1/x.srt"},{"lang":"中文","url":"https://sub.example/track.vtt"},{"url":"https://sub.example/track.vtt"}]}}`))
	choices := reply.directChoices(nil, false)
	if !ok || len(choices) != 1 || len(choices[0].subs) != 1 || choices[0].subs[0].label != "中文" {
		t.Fatal(choices)
	}
	client := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "sub.example" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected subtitle request")
		}
		return updateResponse(200, "WEBVTT\n\n00:00:01.000 --> 00:00:03.000\n你好\n"), nil
	})}
	cues := readTVSubtitles(t.Context(), client, choices[0].subs[0])
	if subtitleAt(cues, 1500) != "你好" || subtitleAt(cues, 3500) != "" {
		t.Fatal(cues)
	}
}

func TestCMSSubscriptionParser(t *testing.T) {
	c := newAPIClient("https://site.example", "private")
	c.direct = newDirectCatalog()
	site := cmsSite{Key: "public", API: "https://feed.example/api.php/provide/vod", Parses: []boxParse{{Type: 1, URL: "https://parser.example/p?url=", Flags: []string{"vip"}}}}
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	previous := jsonParseGet
	defer func() { jsonParseGet = previous }()
	calls := 0
	jsonParseGet = func(ctx context.Context, endpoint string, headers map[string]string) ([]byte, error) {
		calls++
		if endpoint != "https://parser.example/p?url=https%3A%2F%2Fplayer.example%2Fplay%2F1" {
			t.Fatal(endpoint)
		}
		return []byte(`{"data":{"url":"https://media.example/ep1.mp4"}}`), nil
	}
	item := cmsVideo{ID: "1", Title: "剧", From: "vip", Play: "1$https://player.example/play/1#2$https://media.example/ep2.mp4"}.result(site)
	if err := c.resolveTVBoxEpisode(t.Context(), &item, 0); err != nil || item.Episodes[0] != "https://media.example/ep1.mp4" {
		t.Fatal(err, item.Episodes)
	}
	if err := c.resolveTVBoxEpisode(t.Context(), &item, 1); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestManagedMyTVModule(t *testing.T) {
	const source = `import {net} from 'catvod';
 export default class {
   async init(ext) { this.label = ext; }
   async search(word) {
    let r=await net.req("https://feed.example/search",{headers:{"X-From-Script":"no"}});
    local.set("series",r.content);
    return {list:[{vod_id:r.content,vod_name:word}]};
   }
   detail(id){
    if(local.get("series")!==id)throw Error("missing state");
    return {list:[{vod_id:id,vod_name:this.label,vod_play_from:"line",vod_play_url:"EP01$opaque"}]};
   }
   async play(flag,id){
    if(id==="blocked")return await net.req("https://other.example/");
    return {url:[{name:flag,url:"https://media.example/"+id+".mp4"}]};
   }
 }`
	d := newDirectCatalog()
	site := cmsSite{Key: "tb_js_0123456789abcdefabcd", Name: "JS", Plugin: &phoneSpider{Engine: "js", Spider: "js", Ext: "剧", Jar: "https://plugin.example/site.js", Hosts: []string{"feed.example"}, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source)))}}
	p := &cmsPlan{Version: 1, Sources: []cmsSite{site}}
	d.plan = p
	loads := 0
	d.runSpider = func(ctx context.Context, s phoneSpider, op, v, f string) (string, error) {
		if op != "module" {
			return "", fmt.Errorf("unexpected native op %s", op)
		}
		loads++
		return source, nil
	}
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "feed.example" || r.Header.Get("X-From-Script") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected network request %v", r.URL)
		}
		return updateResponse(200, "123"), nil
	})
	results, err := d.spiderList(t.Context(), site, p, "wd", "剧")
	if err != nil || len(results) != 1 || results[0].ID != "123" {
		t.Fatal("search", err, results)
	}
	details, err := d.spiderList(t.Context(), site, p, "ids", "123")
	if err != nil || len(details) != 1 || len(details[0].spiderEpisodes) != 1 {
		t.Fatal("detail", err, details)
	}
	c := newAPIClient("https://site.example", "secret")
	c.direct = d
	choices, err := c.spiderChoices(t.Context(), p, site, details[0].spiderEpisodes[0])
	if err != nil || len(choices) != 1 || choices[0].url != "https://media.example/opaque.mp4" || loads != 1 {
		t.Fatal("play", err, choices, loads)
	}
	if _, err = d.invokeSpider(t.Context(), p, site, "play", "blocked", "line"); err != spiderIssue("denied") {
		t.Fatal("allowed foreign host", err)
	}
	c.resetSpiderPlan()
	if len(d.scripts) != 0 {
		t.Fatal("script state survived sign-out")
	}
}
