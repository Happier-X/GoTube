package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestDiskPlanRequiresSessionAndServer(t *testing.T) {
	dir := t.TempDir()
	token := strings.Repeat("x", 48)
	client := func() *apiClient {
		c := newAPIClient("https://site.example", token)
		c.direct = newDirectCatalog()
		c.scope = &sourceScope{}
		c.restorePhoneCache(&deviceStore{dir: dir}, "viewer")
		return c
	}
	c := client()
	plan := largePlan(300)
	plan.Revision = strings.Repeat("a", 64)
	c.direct.mu.Lock()
	c.installPlanLocked(plan)
	c.direct.mu.Unlock()
	path, _ := c.planDisk()
	c.direct.planWrites.Wait()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s299.example") {
		t.Fatal("unencrypted plan")
	}
	next := client()
	if next.direct.plan != nil {
		t.Fatal("used before confirmation")
	}
	next.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("known") != plan.Revision {
			t.Error("missing revision")
		}
		return updateResponse(200, fmt.Sprintf(`{"Mobile":{"Special":[],"Plan":{"version":2,"total":300,"revision":"%s","unchanged":true,"sources":[]}}}`, plan.Revision)), nil
	})
	if !next.scope.bootstrap(t.Context(), next) || next.direct.plan == nil || len(next.direct.plan.Sources) != 300 {
		t.Fatal("failed to restore")
	}
	revoked := client()
	revoked.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
		return updateResponse(200, `{"Mobile":{"Special":[],"Plan":{"version":2,"total":0,"revision":"changed","sources":[]}}}`), nil
	})
	if !revoked.scope.bootstrap(t.Context(), revoked) || revoked.direct.plan != nil {
		t.Fatal("revoked plan reused")
	}
	next.setToken(strings.Repeat("b", 48))
	if next.readPlanDisk() != nil {
		t.Fatal("cross session reuse")
	}
	raw[len(raw)-1] ^= 1
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if c.readPlanDisk() != nil {
		t.Fatal("corrupt cache used")
	}
}

func TestRestartSyncsOnlyChangedBlock(t *testing.T) {
	dir := t.TempDir()
	client := func() *apiClient {
		c := newAPIClient("https://site.example", strings.Repeat("x", 48))
		c.direct = newDirectCatalog()
		c.scope = &sourceScope{}
		c.restorePhoneCache(&deviceStore{dir: dir}, "viewer")
		return c
	}
	old := largePlan(600)
	old.Revision = strings.Repeat("a", 64)
	for i := 0; i < old.Total; i += planBlock {
		old.Blocks = append(old.Blocks, fmt.Sprintf("%064x", i))
	}
	c := client()
	c.direct.mu.Lock()
	c.installPlanLocked(old)
	c.direct.mu.Unlock()
	c.direct.planWrites.Wait()
	first := cmsPlan{Version: 2, Total: 600, Revision: strings.Repeat("b", 64), Blocks: old.Blocks[:16], TailBlocks: append([]string(nil), old.Blocks[16:]...), Blocked: []string{"new-policy"}}
	first.TailBlocks[0] = strings.Repeat("c", 64)
	second := cmsPlan{Version: 2, Total: 600, Revision: first.Revision, Blocks: first.TailBlocks[:16], Sources: append([]cmsSite(nil), old.Sources[256:272]...)}
	second.Sources[0].Key = "replacement"
	response := func(v any) *http.Response {
		data, _ := json.Marshal(v)
		return updateResponse(200, string(data))
	}
	next := client()
	var calls atomic.Int32
	next.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		q := r.URL.Query()
		if r.URL.Path == "/api/server-config" && q.Get("manifest") == "1" && q.Get("known") == old.Revision && q.Get("blocks") == strings.Join(old.Blocks[:16], ",") {
			return response(map[string]any{"Mobile": map[string]any{"Special": []string{}, "Plan": first}}), nil
		}
		if q.Get("offset") == "256" && q.Get("blocks") == strings.Join(old.Blocks[16:32], ",") {
			return response(second), nil
		}
		t.Error("unexpected request", r.URL.Path, q.Get("offset"))
		return updateResponse(500, ""), nil
	})
	if !next.scope.bootstrap(t.Context(), next) {
		t.Fatal("bootstrap")
	}
	got := next.directPlan(t.Context())
	next.direct.planWrites.Wait()
	if got == nil || got.site("s256") != nil || got.site("replacement") == nil || got.site("s599") == nil || calls.Load() != 2 || len(got.Blocked) != 1 || got.Blocked[0] != "new-policy" {
		t.Fatal("bad incremental restart", calls.Load())
	}
	// A search before home bootstrap must confirm the updated snapshot too.
	search := client()
	search.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Query().Get("known") != first.Revision {
			t.Error("stale disk revision")
		}
		return response(cmsPlan{Version: 2, Total: 600, Revision: first.Revision, Unchanged: true, Server: true}), nil
	})
	restored := search.directPlan(t.Context())
	if restored == nil || !restored.Server || restored.site("replacement") == nil || restored.site("s256") != nil {
		t.Fatal("search restored stale policy or rows")
	}
}

func TestAdaptiveDetailGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		c.installPlanLocked(largePlan(1))
		d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) { return playable("s0"), nil })
		for _, want := range []time.Duration{cmsHeadStart, cmsHeadStart, 350 * time.Millisecond} {
			start := time.Now()
			if _, err := c.detail(t.Context(), "s0", "1", true); err != nil || time.Since(start) != want {
				t.Fatal(err, time.Since(start))
			}
			synctest.Wait()
		}
		c.switchNetwork("wifi")
		if delay, _ := d.detailDelay("s0", time.Now()); delay != cmsHeadStart {
			t.Fatal("network leaked")
		}
	})
}

func TestSlowRelayShortensForegroundGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		c.installPlanLocked(largePlan(1))
		d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) { <-r.Context().Done(); return nil, r.Context().Err() })
		latency := 900 * time.Millisecond
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) { time.Sleep(latency); return playable("s0"), nil })
		check := func(ctx context.Context, grace time.Duration) {
			t.Helper()
			start := time.Now()
			if _, err := c.detail(ctx, "s0", "1", true); err != nil || time.Since(start) != grace+latency {
				t.Fatal(err, time.Since(start), grace+latency)
			}
			synctest.Wait()
		}
		check(t.Context(), cmsHeadStart)
		check(t.Context(), cmsHeadStart)
		check(t.Context(), 150*time.Millisecond)
		check(context.WithValue(t.Context(), spiderPreloadKey{}, true), cmsHeadStart)
		latency = 100 * time.Millisecond
		check(t.Context(), 150*time.Millisecond)
		if delay, _ := d.detailDelay("s0", time.Now()); delay <= 150*time.Millisecond || delay >= 350*time.Millisecond {
			t.Fatal(delay)
		}
		time.Sleep(6 * time.Minute)
		if delay, _ := d.detailDelay("s0", time.Now()); delay != cmsHeadStart {
			t.Fatal(delay)
		}
	})
}

func TestWarmSecondPluginRequiresCapacityAndHistory(t *testing.T) {
	d := newDirectCatalog()
	a, b := scanSite("a", "a"), scanSite("b", "b")
	now := time.Now()
	d.plan = &cmsPlan{Sources: []cmsSite{a, b}}
	d.wifiReady = true
	d.warmedDigest = a.Plugin.SHA256
	d.warmAttempts = 1
	d.expires = now.Add(time.Minute)
	d.ranking = sourceSpeeds{a.Key: {Updated: now, Start: time.Millisecond, Plays: 8}, b.Key: {Updated: now, Start: time.Second, Plays: 2}}
	if d.warmCandidate(now) != nil {
		t.Fatal("device capacity")
	}
	d.spiderWorkers = 3
	if d.warmCandidate(now) != nil {
		t.Fatal("insufficient history or duplicate")
	}
	d.ranking[b.Key] = sourceSpeed{Updated: now, Start: time.Second, Plays: 3}
	if got := d.warmCandidate(now); got == nil || got.Key != b.Key {
		t.Fatal("second plugin ignored")
	}
}

func TestWarmRetryBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		c.playbackSettings = &deviceStore{dir: t.TempDir()}
		if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base, NextEpisodePreCache: true}); err != nil {
			t.Fatal(err)
		}
		site := scanSite("a", "a")
		d.wifiReady = true
		d.ranking = sourceSpeeds{site.Key: {Start: time.Second, Updated: time.Now()}}
		calls := 0
		d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
			calls++
			return "", spiderIssue("download")
		}
		d.mu.Lock()
		c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
		d.mu.Unlock()
		synctest.Wait()
		for _, want := range []int{1, 2, 2} {
			synctest.Wait()
			if calls != want {
				t.Fatal("retry required a network event", calls, want)
			}
			d.mu.Lock()
			c.preparePluginLocked()
			d.mu.Unlock()
			synctest.Wait()
			if calls != want {
				t.Fatal(calls, want)
			}
			time.Sleep(31 * time.Second)
		}
	})
}

func TestWarmRetryStopsOffscreen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		c.playbackSettings = &deviceStore{dir: t.TempDir()}
		if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base, NextEpisodePreCache: true}); err != nil {
			t.Fatal(err)
		}
		site := scanSite("a", "a")
		d.wifiReady = true
		d.ranking = sourceSpeeds{site.Key: {Start: time.Second, Updated: time.Now()}}
		calls := 0
		d.runSpider = func(ctx context.Context, _ phoneSpider, op, _, _ string) (string, error) {
			if op != "warm" {
				t.Error("unexpected plugin call")
			}
			calls++
			if calls == 1 {
				return "", spiderIssue("download")
			}
			<-ctx.Done()
			return "", ctx.Err()
		}
		d.mu.Lock()
		c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
		d.mu.Unlock()
		synctest.Wait()
		time.Sleep(29 * time.Second)
		c.pauseWarm(true)
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if calls != 1 || d.warmTimer != nil {
			t.Fatal("background retry")
		}
		c.pauseWarm(false)
		synctest.Wait()
		if calls != 2 || !d.preparedPlugin {
			t.Fatal("retry missing on resume")
		}
		d.mu.Lock()
		d.wifiReady = false
		c.preparePluginLocked()
		d.mu.Unlock()
		synctest.Wait()
		if d.preparedPlugin || d.stopWarm != nil {
			t.Fatal("warm operation not cancelled")
		}
	})
}
