package main

import (
	"context"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func scanSite(key, jar string) cmsSite {
	return cmsSite{Key: "tb_jar_" + strings.Repeat(key, 20), Plugin: &phoneSpider{
		Spider: "Example", SiteKey: key, Jar: "https://cdn.example/" + jar + ".jar", SHA256: strings.Repeat(jar, 64),
	}}
}

func TestPluginStartDiversity(t *testing.T) {
	a, b, c, d, e := scanSite("a", "a"), scanSite("b", "a"), scanSite("c", "a"), scanSite("d", "b"), scanSite("e", "c")
	now := time.Now()
	for _, tc := range []struct {
		rank    sourceSpeeds
		visited map[string]bool
		want    string
	}{
		{nil, nil, "adebc"},
		{nil, map[string]bool{d.Key: true, e.Key: true}, "abcde"},
		{sourceSpeeds{a.Key: {Updated: now, Start: time.Second}, b.Key: {Updated: now, Start: time.Second}}, nil, "abdce"},
	} {
		sites := []cmsSite{a, b, c, d, e}
		queue := newPluginQueue(sites, tc.rank, tc.visited, now)
		var order string
		var active []cmsSite
		for i := range sites {
			if i == 3 {
				for _, site := range active {
					queue.finish(site)
				}
			}
			s := queue.take()
			active = append(active, s)
			order += s.Plugin.SiteKey
		}
		if order != tc.want {
			t.Fatal(order, tc.want)
		}
	}
}

func TestPluginRefillAvoidsBusyDownload(t *testing.T) {
	a, b, c, d, e := scanSite("a", "a"), scanSite("b", "a"), scanSite("c", "b"), scanSite("d", "c"), scanSite("e", "d")
	b.Plugin.Jar = "https://mirror.example/a.jar"
	q := newPluginQueue([]cmsSite{a, b, c, d, e}, nil, nil, time.Now())
	// Two workers. A remains stalled while the other finishes C and D.
	for _, want := range []cmsSite{a, c, d, e, b} {
		got := q.take()
		if got.Key != want.Key {
			t.Fatalf("got %s want %s", got.Key, want.Key)
		}
		if got.Key != a.Key {
			q.finish(got)
		}
	}
	q.finish(a)
	if len(q.heads) != 0 || len(q.busy) != 0 {
		t.Fatal("queue did not drain")
	}
}

func TestPluginScanStreamsBeforeSharedDownloadCompletes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		d.spiderWorkers = 2
		d.plan = &cmsPlan{Version: 2, Sources: []cmsSite{scanSite("a", "a"), scanSite("b", "a"), scanSite("c", "b"), scanSite("d", "c")}}
		start := time.Now()
		d.runSpider = func(ctx context.Context, s phoneSpider, op, value, flag string) (string, error) {
			switch s.SiteKey {
			case "a", "b":
				time.Sleep(5 * time.Second)
			case "c":
				time.Sleep(100 * time.Millisecond)
			case "d":
				time.Sleep(100 * time.Millisecond)
				return `{"list":[{"vod_id":"1","vod_name":"电影"}]}`, nil
			}
			return `{"list":[]}`, nil
		}
		var first time.Duration
		err := c.hybridSearch(t.Context(), d.plan, "电影", false, false, false, func(batch []searchResult) {
			if len(batch) > 0 && first == 0 {
				first = time.Since(start)
			}
		})
		if err != nil || first != 200*time.Millisecond {
			t.Fatal(first, err)
		}
	})
}

func TestPluginRefillRestoresPriority(t *testing.T) {
	a, b, c, d := scanSite("a", "a"), scanSite("b", "a"), scanSite("c", "b"), scanSite("d", "c")
	q := newPluginQueue([]cmsSite{a, b, c, d}, nil, nil, time.Now())
	first, second := q.take(), q.take()
	q.finish(first)
	if first.Key != a.Key || second.Key != c.Key || q.take().Key != b.Key {
		t.Fatal("released group lost priority")
	}
}

func TestFailedDownloadIsScopedToSearch(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	d.spiderWorkers = 1
	p := &cmsPlan{Version: 2, Sources: []cmsSite{scanSite("a", "a"), scanSite("b", "a"), scanSite("c", "a"), scanSite("d", "b")}}
	d.plan = p
	cached := scanSite("e", "a")
	p.Sources = append(p.Sources, cached)
	d.cache[phoneKey(cached.Key, cached.cacheIdentity(), "wd", "电影")] = cmsSnapshot{
		source: cached.Key, until: time.Now().Add(time.Minute), items: []searchResult{{Source: cached.Key, ID: "cached"}},
	}
	var calls string
	d.runSpider = func(_ context.Context, s phoneSpider, op, value, flag string) (string, error) {
		calls += s.SiteKey
		if s.SiteKey == "a" {
			return "", spiderIssue("download")
		}
		return `{"list":[{"vod_id":"1","vod_name":"电影"}]}`, nil
	}
	search := func() {
		t.Helper()
		hit := false
		if err := c.hybridSearch(t.Context(), p, "电影", false, false, false, func(batch []searchResult) {
			for _, item := range batch {
				if item.ID == "cached" {
					hit = true
				}
			}
		}); err != nil {
			t.Fatal(err)
		}
		if !hit {
			t.Fatal("download failure suppressed an existing result")
		}
	}
	search()
	if calls != "ad" || len(d.cooldown) > 0 {
		t.Fatal(calls, d.cooldown)
	}
	if _, err := d.invokeSpider(t.Context(), p, p.Sources[1], "play", "ep", ""); err != nil || calls != "adb" {
		t.Fatal(calls, err)
	}
	calls = ""
	d.runSpider = func(_ context.Context, s phoneSpider, op, value, flag string) (string, error) {
		calls += s.SiteKey
		if s.SiteKey == "a" {
			return "", spiderIssue("init")
		}
		return `{"list":[{"vod_id":"1","vod_name":"电影"}]}`, nil
	}
	search()
	if calls != "abc" {
		t.Fatal("retry or independent site skipped", calls)
	}
}
