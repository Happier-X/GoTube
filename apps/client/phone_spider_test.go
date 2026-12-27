package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestPhoneSpiderFlow(t *testing.T) {
	for _, kind := range []string{"jar", "js", "drpy"} {
		t.Run(kind, func(t *testing.T) { testPhoneSpiderFlow(t, kind) })
	}
}

func testPhoneSpiderFlow(t *testing.T, kind string) {
	c := newAPIClient("https://site.example", "token")
	c.direct = newDirectCatalog()
	store := &deviceStore{dir: t.TempDir()}
	c.playbackSettings = store
	if c.spiderEnabled() {
		t.Fatal("default trust")
	}
	if err := store.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	key := "tb_" + kind + "_0123456789abcdefabcd"
	jar := "https://plugin.example/provider.jar"
	name, engine := "Demo", ""
	if kind != "jar" {
		name, engine = kind, kind
		jar = "https://plugin.example/provider.js"
	}
	calls := 0
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/search/plan" || r.URL.Query().Get("spider") != "1" || r.URL.Query().Get("js") != "1" {
			t.Error("server received a phone-only query", r.URL)
			return updateResponse(500, ""), nil
		}
		return updateResponse(200, `{"version":1,"server":false,"sources":[{"key":"`+key+`","name":"本地","api":"","plugin":{"jar":"`+jar+`","sha256":"`+strings.Repeat("a", 64)+`","hosts":["media.example"],"engine":"`+engine+`","spider":"`+name+`","ext":"test"}}]}`), nil
	})
	c.direct.runSpider = func(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
		calls++
		if p.Spider != name || p.Engine != engine || p.Ext != "test" || p.Jar != jar {
			t.Error(p)
		}
		switch op {
		case "search":
			if value != "电影" {
				t.Error(value)
			}
			return `{"list":[{"vod_id":"x/1","vod_name":"电影"}]}`, nil
		case "detail":
			if value != "x/1" {
				t.Error(value)
			}
			return `{"list":[{"vod_id":"x/1","vod_name":"电影","vod_play_url":"单集$X$$$上$A#下$B","vod_play_from":"a$$$b"}]}`, nil
		case "play":
			if value != "B" || flag != "b" {
				t.Error(flag, value)
			}
			return `{"parse":0,"url":"https://media.example/b.mp4"}`, nil
		}
		return "", errSpider
	}
	hits, err := c.searchScopedOptions(t.Context(), "电影", false, false, false)
	if err != nil || len(hits) != 1 || hits[0].Source != key || len(hits[0].Episodes) > 0 {
		t.Fatal(err, hits)
	}
	detail, err := c.detail(t.Context(), key, hits[0].ID, false)
	if err != nil || len(detail.Episodes) != 2 || detail.EpisodeTitles[1] != "下" || calls != 2 {
		t.Fatal(err, detail, calls)
	}
	ready, err := c.episodeDetails(t.Context(), detail, 1)
	if err != nil || calls != 3 || ready.Episodes[1] != "https://media.example/b.mp4" || detail.Episodes[1] == ready.Episodes[1] {
		t.Fatal(err, calls, ready)
	}
	c.direct.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		return `{"parse":1,"url":"https://media.example/page"}`, nil
	}
	if c.resolveTVBoxEpisode(t.Context(), &detail, 1) == nil {
		t.Fatal("accepted secondary parsing")
	}
	if err := store.saveSettings(settings{}); err != nil {
		t.Fatal(err)
	}
	c.resetSpiderPlan()
	if c.resolveTVBoxEpisode(t.Context(), &detail, 1) == nil {
		t.Fatal("used after revocation")
	}
}

func TestSpiderPlanRejectsUnsafeRules(t *testing.T) {
	c := newAPIClient("https://site.example", "token")
	c.direct = newDirectCatalog()
	store := &deviceStore{dir: t.TempDir()}
	c.playbackSettings = store
	p := &phoneSpider{Spider: "Test", Jar: "https://example.org/plugin.jar", SHA256: strings.Repeat("b", 64), Hosts: []string{"media.example"}}
	site := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: p}
	if !site.validSpider() {
		t.Fatal("valid plugin rejected")
	}
	plan := cmsPlan{Version: 1, Sources: []cmsSite{site}}
	if c.installPlanLocked(plan) != nil {
		t.Fatal("plugin authorized without consent")
	}
	for _, bad := range []string{"https://127.0.0.1/a", "http://example.org/a", "https://x:y@example.org/a", "https://example.org/a?token=bad", "https://a.internal/a"} {
		q := *p
		q.Jar = bad
		site.Plugin = &q
		if site.validSpider() {
			t.Fatal(bad)
		}
	}
}

func TestPhoneSpiderStatusAndRetry(t *testing.T) {
	c := newAPIClient("https://site.example", "token")
	d := newDirectCatalog()
	c.direct, c.playbackSettings = d, &deviceStore{dir: t.TempDir()}
	if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	s := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Name: "本地示例", Plugin: &phoneSpider{
		Spider: "Example", SiteKey: "原站", Jar: "https://example.org/plugin.jar", SHA256: strings.Repeat("a", 64), Ext: "private-parameter",
	}}
	plan := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{s}})
	if plan == nil {
		t.Fatal("plan rejected")
	}
	calls := 0
	failure := error(nil)
	d.runSpider = func(_ context.Context, rule phoneSpider, op, value, flag string) (string, error) {
		calls++
		if rule.SiteKey != "原站" || len(d.slots) != 0 {
			t.Fatal("wrong site or CMS queue occupied")
		}
		return `{"list":[]}`, failure
	}
	lookup := func(refresh bool) error {
		_, err := d.lookup(t.Context(), plan, s, "wd", "private-query", refresh)
		return err
	}
	for _, issue := range []error{spiderIssue("busy"), spiderIssue("loading"), context.Canceled, spiderIssue("download")} {
		failure = issue
		if err := lookup(false); err != issue || len(d.cooldown) != 0 {
			t.Fatal(err, d.cooldown)
		}
	}
	failure = spiderIssue("class")
	if lookup(false) != failure || lookup(false) != failure || calls != 5 {
		t.Fatal("failure reason lost", calls)
	}
	status := c.spiderSummary()
	if !strings.Contains(status, "本地示例") || !strings.Contains(status, "爬虫类") || strings.Contains(status, "private") {
		t.Fatal(status)
	}
	failure = nil
	if err := lookup(true); err != nil || !strings.Contains(c.spiderSummary(), "调用成功") {
		t.Fatal(err, c.spiderSummary())
	}
	c.resetSpiderPlan()
	if lookup(false) != errSpider || calls != 6 || len(d.spiderStatus) != 0 {
		t.Fatal("stale plan used after reset")
	}
}
