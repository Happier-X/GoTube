package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

func TestConcurrentDetailAndFirstPlay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		p := c.installPlanLocked(largePlan(1))
		const id = "1234567890123456789"
		var calls atomic.Int32
		release := make(chan struct{})
		d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			select {
			case <-release:
				return updateResponse(200, cmsFixture), nil
			case <-r.Context().Done():
				return nil, r.Context().Err()
			}
		})
		results := make(chan searchResult, 2)
		load := func(play bool) {
			v, err := c.detail(t.Context(), p.Sources[0].Key, id, play)
			if err != nil {
				t.Error(err)
			}
			results <- v
		}
		go load(false)
		synctest.Wait()
		go load(true)
		synctest.Wait()
		close(release)
		a, b := <-results, <-results
		if calls.Load() != 1 || len(a.Episodes) != 2 || len(b.Episodes) != 2 {
			t.Fatal("duplicate lookup", calls.Load())
		}
		a.Episodes[0] = "changed"
		if b.Episodes[0] == "changed" {
			t.Fatal("shared mutable result")
		}
		load(true)
		if calls.Load() != 2 {
			t.Fatal("explicit retry used previous detail")
		}
	})
}

func TestForegroundDoesNotWaitForPreload(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		p := c.installPlanLocked(largePlan(1))
		const id = "1234567890123456789"
		started := make(chan struct{})
		d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Context().Value(spiderPreloadKey{}) != nil {
				close(started)
				<-r.Context().Done()
				return nil, r.Context().Err()
			}
			return updateResponse(200, cmsFixture), nil
		})
		preload, stop := context.WithCancel(context.WithValue(t.Context(), spiderPreloadKey{}, true))
		defer stop()
		go d.lookup(preload, p, p.Sources[0], "ids", id, true)
		<-started
		done := make(chan error, 1)
		go func() {
			_, err := d.lookup(t.Context(), p, p.Sources[0], "ids", id, true)
			done <- err
		}()
		synctest.Wait()
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		default:
			t.Fatal("manual play queued behind preload")
		}
	})
}

func TestPluginDetailWaiterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := newDirectCatalog()
		s := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: &phoneSpider{Spider: "Test", Jar: "https://cdn.example/test.jar", SHA256: strings.Repeat("a", 64)}}
		p := &cmsPlan{Sources: []cmsSite{s}}
		d.plan = p
		release := make(chan struct{})
		var calls atomic.Int32
		d.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
			calls.Add(1)
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-release:
				return `{"list":[{"vod_id":"1","vod_name":"剧","vod_play_url":"1$first"}]}`, nil
			}
		}
		load := func(ctx context.Context, play bool) <-chan error {
			done := make(chan error, 1)
			go func() { _, err := d.lookup(ctx, p, s, "ids", "1", play); done <- err }()
			synctest.Wait()
			return done
		}
		ctx, cancel := context.WithCancel(t.Context())
		meta := load(ctx, false)
		play := load(t.Context(), true)
		cancel()
		if <-meta != context.Canceled {
			t.Fatal("metadata did not cancel")
		}
		close(release)
		if err := <-play; err != nil || calls.Load() != 1 {
			t.Fatal(err, calls.Load())
		}
		synctest.Wait()
		release = make(chan struct{})
		ctx, stop := context.WithCancel(t.Context())
		retry := load(ctx, true)
		stop()
		if <-retry != context.Canceled {
			t.Fatal("retry did not cancel")
		}
		synctest.Wait()
		if len(d.pendingDetails) != 0 || len(d.spiderPlayback) != 0 {
			t.Fatal("left running after last waiter")
		}
		again := load(t.Context(), true)
		(&apiClient{direct: d}).resetSpiderPlan()
		if <-again == nil {
			t.Fatal("old subscription returned data")
		}
	})
}
