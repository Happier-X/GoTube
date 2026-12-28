package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func largePlan(n int) cmsPlan {
	plan := cmsPlan{Version: 2, Total: n, Revision: "snapshot", Pages: 1}
	for i := 0; i < n; i++ {
		plan.Sources = append(plan.Sources, cmsSite{Key: fmt.Sprintf("s%d", i), API: fmt.Sprintf("https://s%d.example/api.php/provide/vod", i)})
	}
	return plan
}

func TestColdPlanPairsKeepOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		c.direct = newDirectCatalog()
		all := largePlan(1100)
		first := all
		first.Sources = all.Sources[:planPage:planPage]
		var calls, active, peak atomic.Int32
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			start, err := strconv.Atoi(r.URL.Query().Get("offset"))
			if err != nil || start < planPage || start >= all.Total || start%planPage != 0 {
				return updateResponse(400, ""), nil
			}
			calls.Add(1)
			n := active.Add(1)
			defer active.Add(-1)
			for old := peak.Load(); old < n && !peak.CompareAndSwap(old, n); old = peak.Load() {
			}
			if start/planPage%2 == 0 {
				time.Sleep(80 * time.Millisecond)
			} else {
				time.Sleep(100 * time.Millisecond)
			}
			page := all
			page.Sources = all.Sources[start:min(start+planPage, all.Total)]
			raw, _ := json.Marshal(page)
			return updateResponse(200, string(raw)), nil
		})
		start := time.Now()
		got, err := c.readDirectPlan(t.Context(), &first, nil)
		if err != nil || calls.Load() != 4 || peak.Load() != 2 || time.Since(start) != 200*time.Millisecond || len(got.Sources) != all.Total {
			t.Fatal(err, calls.Load(), peak.Load(), time.Since(start), len(got.Sources))
		}
		for i, s := range got.Sources {
			if s.Key != all.Sources[i].Key {
				t.Fatal("reordered source", i, s.Key)
			}
		}
	})
}

func TestColdPlanCancelsSiblingOnRevisionChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		c.direct = newDirectCatalog()
		first := largePlan(600)
		first.Sources = first.Sources[:planPage:planPage]
		started, stopped := make(chan struct{}), make(chan struct{})
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Query().Get("offset") == "256" {
				close(started)
				<-r.Context().Done()
				close(stopped)
				return nil, r.Context().Err()
			}
			<-started
			return updateResponse(200, `{"version":2,"total":600,"revision":"revoked"}`), nil
		})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		got, err := c.readDirectPlan(ctx, &first, nil)
		if err == nil || ctx.Err() != nil || len(got.Sources) != 0 {
			t.Fatal("invalid partial plan", err)
		}
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("sibling request not cancelled")
		}
	})
}

func TestMobilePlanPaging(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	plan := largePlan(300)
	first := plan
	first.Sources = plan.Sources[:256:256]
	last := plan
	last.Sources = plan.Sources[256:]
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("offset") != "256" || r.URL.Query().Get("plan") != "2" {
			t.Fatal(r.URL)
		}
		raw, _ := json.Marshal(last)
		return updateResponse(200, string(raw)), nil
	})
	if c.installPlanLocked(first) != nil {
		t.Fatal("installed a partial plan")
	}
	got, err := c.readDirectPlan(t.Context(), &first, nil)
	if err != nil || c.installPlanLocked(got) == nil || len(got.Sources) != 300 {
		t.Fatal(err, len(got.Sources))
	}
	last.Revision = "changed"
	if _, err := c.readDirectPlan(t.Context(), &first, nil); err == nil {
		t.Fatal("combined different permission snapshots")
	}
}

func TestMobilePlanDelta(t *testing.T) {
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	old := largePlan(32)
	old.Blocks = []string{a, b}
	if old.blockParams(0) == "" || old.blockParams(256) != "" {
		t.Fatal("wrong page hashes")
	}
	patch := cmsPlan{Total: 17, Blocks: []string{a, c}, Sources: []cmsSite{{Key: "updated"}}}
	if !patch.restoreBlocks(&old, 0) || len(patch.Sources) != 17 || patch.Sources[15].Key != "s15" || patch.Sources[16].Key != "updated" || old.Sources[16].Key != "s16" {
		t.Fatal("bad delta")
	}
	broken := cmsPlan{Total: 17, Blocks: []string{a, c}}
	if broken.restoreBlocks(&old, 0) {
		t.Fatal("accepted missing rows")
	}
	deleted := cmsPlan{Total: 16, Blocks: []string{a}}
	if !deleted.restoreBlocks(&old, 0) || len(deleted.Sources) != 16 {
		t.Fatal("retained deleted sources")
	}
}

func TestSkipUnchangedPlanPages(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	old := largePlan(300)
	for range 19 {
		old.Blocks = append(old.Blocks, strings.Repeat("a", 64))
	}
	c.installPlanLocked(old)
	patch := cmsPlan{Version: 2, Total: 300, Revision: "changed", Blocks: append([]string(nil), old.Blocks[:16]...), TailBlocks: old.Blocks[16:], Sources: append([]cmsSite(nil), old.Sources[:16]...)}
	patch.Blocks[0] = strings.Repeat("b", 64)
	patch.Sources[0].Key = "new"
	data, _ := json.Marshal(patch)
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("manifest") != "1" || r.URL.Query().Has("offset") {
			t.Fatal(r.URL)
		}
		return updateResponse(200, string(data)), nil
	})
	got, err := c.readDirectPlan(t.Context(), nil, nil)
	if err != nil || len(got.Sources) != 300 || got.Sources[0].Key != "new" || got.Sources[299].Key != "s299" || len(got.Blocks) != 19 || len(got.TailBlocks) != 0 {
		t.Fatal(err, len(got.Sources))
	}
	patch.Total = 299
	if patch.reusePage(&old, 256) {
		t.Fatal("retained deleted row")
	}
	patch.Total = 300
	patch.TailBlocks = []string{patch.Blocks[0], old.Blocks[17], old.Blocks[18]}
	if patch.reusePage(&old, 256) {
		t.Fatal("skipped changed page")
	}
}

func TestPlanRefreshKeepsOnlyUnchangedSources(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	old := c.installPlanLocked(largePlan(4))
	var requests atomic.Int32
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests.Add(1)
		return updateResponse(200, cmsFixture), nil
	})
	for _, s := range old.Sources {
		if _, err := d.lookup(t.Context(), old, s, "wd", "电影", false); err != nil {
			t.Fatal(err)
		}
	}
	s := old.Sources[0]
	key := phoneKey(s.Key, s.API, "wd", "电影")
	before := d.cache[key]
	d.nextCMS = searchCursor{query: "电影", visited: map[string]bool{"s0": true, "s1": true, "s3": true}}
	d.cooldown["s1"] = time.Now().Add(time.Minute)
	d.cooldown["s3"] = time.Now().Add(time.Minute)
	next := largePlan(3)
	next.Revision = "new"
	next.Sources[1].Name = "改名"
	next.Sources[2].API = "https://new.example/api.php/provide/vod"
	next.Sources[0], next.Sources[2] = next.Sources[2], next.Sources[0]
	raw, _ := json.Marshal(next)
	c.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) { return updateResponse(200, string(raw)), nil })
	d.expires = time.Time{}
	current := c.directPlan(t.Context())
	if current == nil || current.Revision != "new" || len(d.cache) != 1 || len(d.cooldown) != 0 ||
		len(d.nextCMS.visited) != 1 || !d.nextCMS.visited["s0"] || d.cache[key].until != before.until || d.cache[key].searchUntil != before.searchUntil {
		t.Fatal("incorrect selective invalidation")
	}
	for _, site := range current.Sources {
		if _, err := d.lookup(t.Context(), current, site, "wd", "电影", false); err != nil {
			t.Fatal(err)
		}
	}
	if requests.Load() != 6 {
		t.Fatal("expected only two new requests", requests.Load())
	}
	if _, err := d.lookup(t.Context(), old, s, "wd", "电影", false); err == nil {
		t.Fatal("stale plan accessed cache")
	}
	next.Blocked = []string{"隐藏"}
	c.installPlanLocked(next)
	if len(d.cache) != 0 || len(d.nextCMS.visited) != 0 {
		t.Fatal("stale content after filter change")
	}
}

func TestPluginConfigurationChangesInvalidateResults(t *testing.T) {
	site := cmsSite{Key: "plugin", Plugin: &phoneSpider{Ext: "old", Hosts: []string{"a.example"}}}
	other := site
	other.Plugin = &phoneSpider{Ext: "old", Hosts: []string{"a.example"}}
	if !site.sameConfiguration(other) {
		t.Fatal("equivalent plugin was discarded")
	}
	other.Plugin.Hosts[0] = "b.example"
	if site.sameConfiguration(other) {
		t.Fatal("retained changed network permission")
	}
	other.Plugin.Hosts[0] = "a.example"
	other.Plugin.Ext = "new"
	if site.sameConfiguration(other) {
		t.Fatal("retained changed plugin configuration")
	}
}

func TestLargePlanRevalidation(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	previous := c.installPlanLocked(largePlan(300))
	c.direct.expires = time.Time{}
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("known") != "snapshot" {
			t.Error(r.URL)
		}
		return updateResponse(200, `{"version":2,"total":300,"revision":"snapshot","unchanged":true,"sources":[]}`), nil
	})
	if c.directPlan(t.Context()) != previous {
		t.Fatal("discarded unchanged sources")
	}
}

func TestLargePlanSearchAndSelectiveRetry(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	plan := largePlan(60)
	plan.Server = true
	c.installPlanLocked(plan)
	var local, retries, remote atomic.Int32
	c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		local.Add(1)
		if r.URL.Host == "s59.example" {
			return updateResponse(200, cmsFixture), nil
		}
		return updateResponse(503, ""), nil
	})
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if q.Get("directPlan") == "2" && q.Get("local") == "" {
			remote.Add(1)
		} else {
			keys := strings.Split(q.Get("retryLocal"), ",")
			if len(keys) > 24 || keys[0] == "" {
				t.Error(r.URL)
			}
			retries.Add(int32(len(keys)))
		}
		return updateResponse(200, `{"results":[]}`), nil
	})
	items, err := c.search(t.Context(), "剧")
	if err != nil || len(items) == 0 || items[0].Source != "s59" || local.Load() != 60 || retries.Load() != 59 || remote.Load() != 1 {
		t.Fatal(err, len(items), local.Load(), retries.Load(), remote.Load())
	}
}

func TestLargePlanEmptyResultsPreservePlaybackCache(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	plan := c.installPlanLocked(largePlan(70))
	c.direct.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
		return updateResponse(200, `{"list":[]}`), nil
	})
	until := time.Now().Add(time.Minute)
	for i := range 48 {
		c.direct.cache[fmt.Sprint(i)] = cmsSnapshot{until: until, items: []searchResult{{Title: "剧"}}}
	}
	if _, err := c.direct.lookup(t.Context(), plan, plan.Sources[69], "wd", "空", false); err != nil {
		t.Fatal(err)
	}
	for _, entry := range c.direct.cache {
		if len(entry.items) == 0 {
			t.Fatal("empty response evicted playable result")
		}
	}
}

func TestLateSearchPreservesPluginEpisodeSwitch(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	plan := c.installPlanLocked(largePlan(70))
	d.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
		return updateResponse(200, cmsFixture), nil
	})
	now := time.Now()
	for i := range 47 {
		d.cache[fmt.Sprint(i)] = cmsSnapshot{until: now.Add(time.Minute), items: []searchResult{{Title: "剧"}}}
	}
	d.cache["playing"] = cmsSnapshot{until: now.Add(20 * time.Second), playedEpisode: 1, items: []searchResult{{Title: "剧"}}}
	for i := 47; i < 70; i++ {
		if items, err := d.lookup(t.Context(), plan, plan.Sources[i], "wd", "电影", false); err != nil || len(items) == 0 {
			t.Fatal(err)
		}
	}
	if len(d.cache) != 48 || d.cache["playing"].playedEpisode != 1 {
		t.Fatal("episode switch evicted")
	}
	entry := d.cache["playing"]
	entry.until = now.Add(-time.Second)
	d.cache["playing"] = entry
	if _, err := d.lookup(t.Context(), plan, plan.Sources[0], "wd", "电影", false); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.cache["playing"]; ok {
		t.Fatal("expired playback entry retained")
	}
}

func TestSearchResumesAfterRankingChanges(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct = d
	d.slots = make(chan struct{}, 1)
	p := c.installPlanLocked(largePlan(3))
	first, _ := d.nextCMS.begin("电影")
	d.nextCMS.visit(first, "s0", 3)
	d.ranking = sourceSpeeds{"s1": {Updated: time.Now(), Start: time.Millisecond}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	got := make(chan string, 1)
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		got <- r.URL.Host
		cancel()
		return nil, ctx.Err()
	})
	_ = c.hybridSearch(ctx, p, "电影", false, false, false, func([]searchResult) {})
	select {
	case host := <-got:
		if host != "s1.example" {
			t.Fatal(host)
		}
	default:
		t.Fatal("no search")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nextCMS.visit(first, "s2", 3)
	if !d.nextCMS.visited["s1"] || d.nextCMS.visited["s2"] {
		t.Fatal(d.nextCMS)
	}
}

func TestLargePlanRetriesContinuePastSlowSources(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	plan := largePlan(40)
	c.installPlanLocked(plan)
	c.speeds = sourceSpeeds{"s39": {Updated: time.Now(), Start: time.Millisecond}}
	c.syncSearchRanking()
	var fast atomic.Bool
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var calls atomic.Int32
	c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "s39.example" {
			fast.Store(true)
		}
		if calls.Add(1) == int32(cap(c.direct.slots)) {
			cancel()
		}
		<-r.Context().Done()
		return nil, r.Context().Err()
	})
	work, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	_, _ = c.search(work, "电影")
	c.direct.mu.Lock()
	defer c.direct.mu.Unlock()
	if !fast.Load() || calls.Load() != 5 || len(c.direct.nextCMS.visited) != 5 {
		t.Fatal(calls.Load(), c.direct.nextCMS)
	}
}
