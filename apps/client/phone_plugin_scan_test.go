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

func TestSeasonLookupOnlyBroadensMissingSeasonRecovery(t *testing.T) {
	for _, mode := range []string{"recovery", "normal", "hit", "subtitle", "wrong season", "spaced", "fullwidth"} {
		t.Run(mode, func(t *testing.T) {
			c := newAPIClient("https://site.example", "test")
			c.direct = newDirectCatalog()
			p := &cmsPlan{Version: 2, Sources: []cmsSite{scanSite("a", "a")}}
			c.direct.plan = p
			query := "人生一串 第四季"
			wantTitle := "人生一串第四季"
			if mode == "spaced" {
				query = "人生一串 第 四　季"
			}
			if mode == "fullwidth" {
				query, wantTitle = "人生一串 第４季", "人生一串第４季"
			}
			if mode == "subtitle" {
				query += " 特辑"
			}
			var calls []string
			c.direct.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
				calls = append(calls, value)
				if mode == "hit" {
					return `{"list":[{"vod_name":"人生一串第四季","vod_id":"4"}]}`, nil
				}
				if value == "人生一串" {
					return `{"list":[{"vod_name":"人生一串第三季","vod_id":"3"},{"vod_name":"` + wantTitle + `","vod_id":"4"}]}`, nil
				}
				if mode == "wrong season" {
					return `{"list":[{"vod_name":"人生一串第三季","vod_id":"3"}]}`, nil
				}
				return `{"list":[]}`, nil
			}
			ctx := t.Context()
			if mode != "normal" {
				ctx = seasonLookup(ctx, query)
			}
			var got []searchResult
			err := c.hybridSearch(ctx, p, query, false, false, true, func(rows []searchResult) { got = append(got, rows...) })
			wantCalls, wantHits := 1, 0
			if mode == "hit" {
				wantHits = 1
			}
			if mode == "recovery" || mode == "wrong season" || mode == "spaced" || mode == "fullwidth" {
				wantCalls, wantHits = 2, 1
			}
			if err != nil || len(calls) != wantCalls || len(got) != wantHits || len(got) > 0 && got[len(got)-1].Title != wantTitle {
				t.Fatal(err, calls, got)
			}
		})
	}
}

func TestEmptyPluginSearchExpiresBeforeHits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDirectCatalog()
		site := scanSite("a", "a")
		p := &cmsPlan{Version: 2, Sources: []cmsSite{site}}
		d.plan = p
		calls := 0
		d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
			calls++
			if calls == 1 {
				return `{"list":[]}`, nil
			}
			return `{"list":[{"vod_name":"剧","vod_id":"4"}]}`, nil
		}
		for i, wait := range []time.Duration{0, time.Second, 5 * time.Second, 6 * time.Second} {
			time.Sleep(wait)
			rows, err := d.lookup(t.Context(), p, site, "wd", "剧", false)
			if err != nil || calls != 1+i/2 || len(rows) != i/2 {
				t.Fatal(i, calls, rows, err)
			}
		}
	})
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

func TestNativeGuardFailureDoesNotBlockOtherProviders(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	d.spiderWorkers = 1
	a, b, plain := scanSite("a", "a"), scanSite("b", "a"), scanSite("c", "a")
	a.Plugin.Spider = "FirstGuard"
	b.Plugin.Spider = "NextGuard"
	p := c.installPlanLocked(cmsPlan{Version: 2, Total: 3, Sources: []cmsSite{a, b, plain}})
	if p == nil {
		t.Fatal("invalid plan")
	}
	calls := ""
	d.runSpider = func(ctx context.Context, r phoneSpider, op, v, f string) (string, error) {
		calls += r.SiteKey
		if r.Spider == "FirstGuard" {
			return "", spiderIssue("native")
		}
		return "{\"list\":[]}", nil
	}
	if err := c.hybridSearch(t.Context(), p, "电影", false, false, false, func([]searchResult) {}); err != nil || calls != "ac" {
		t.Fatal("expected one native probe and one independent provider", calls, err)
	}
	if _, err := d.invokeSpider(t.Context(), p, b, "search", "电影", ""); err != spiderIssue("native") || calls != "ac" {
		t.Fatal(calls, err)
	}
	if _, err := d.invokeSpider(t.Context(), p, b, "detail", "123", ""); err != nil || calls != "acb" {
		t.Fatal("manual detail blocked by sibling", calls, err)
	}
	if _, err := d.invokeSpider(t.Context(), p, b, "search", "电影", ""); err != nil || calls != "acbb" {
		t.Fatal("successful provider remained blocked", calls, err)
	}
	_, _ = d.invokeSpider(t.Context(), p, a, "search", "电影", "")
	b.Plugin.SHA256 = strings.Repeat("f", 64)
	p = c.installPlanLocked(cmsPlan{Version: 2, Total: 1, Sources: []cmsSite{b}})
	if _, err := d.invokeSpider(t.Context(), p, b, "search", "电影", ""); err != nil || calls != "acbbab" {
		t.Fatal(calls, err)
	}
}

func TestGuardABIFailurePreserved(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	a, b := scanSite("a", "a"), scanSite("b", "a")
	a.Plugin.Spider, b.Plugin.Spider = "FirstGuard", "NextGuard"
	p := c.installPlanLocked(cmsPlan{Version: 2, Total: 2, Sources: []cmsSite{a, b}})
	calls := 0
	d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		calls++
		return "", spiderIssue("abi")
	}
	for _, s := range []cmsSite{a, b} {
		if _, err := d.invokeSpider(t.Context(), p, s, "search", "电影", ""); err != spiderIssue("abi") {
			t.Fatal(err)
		}
	}
	if calls != 1 || !strings.Contains(spiderIssue("abi").Error(), "架构") {
		t.Fatal(calls)
	}
}

func TestGuardSearchFallback(t *testing.T) {
	for _, issue := range []spiderIssue{"native", "native_cache", "abi"} {
		if !sourceUnavailable(issue) {
			t.Fatal(issue)
		}
	}
	r := vodSearchResult{cacheFailed: 2}
	if !r.offerBuiltinSearch() || !strings.Contains(r.summary(), "2 个站点的 Guard 加载失败") {
		t.Fatal(r.summary())
	}
	for _, result := range []vodSearchResult{
		{}, {missingGrant: 1}, {failed: 1},
		{cacheFailed: 1, groups: []searchGroup{{}}},
		{abiFailed: 1, files: []vodFileHit{{}}},
	} {
		if result.offerBuiltinSearch() {
			t.Fatal(result.summary())
		}
	}
}

func TestNativeOnlyScanKeepsReason(t *testing.T) {
	for _, issue := range []spiderIssue{"native", "native_cache", "abi"} {
		t.Run(string(issue), func(t *testing.T) { checkNativeScanReason(t, issue) })
	}
}

func checkNativeScanReason(t *testing.T, issue spiderIssue) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	a := scanSite("a", "a")
	a.Plugin.Spider = "FirstGuard"
	p := c.installPlanLocked(cmsPlan{Version: 2, Total: 1, Sources: []cmsSite{a}})
	d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		return "", issue
	}
	if err := c.hybridSearch(t.Context(), p, "电影", false, false, false, func([]searchResult) {}); err != issue || !sourceUnavailable(err) {
		t.Fatal(err)
	}
}
