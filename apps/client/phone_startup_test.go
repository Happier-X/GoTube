package main

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestSinglePlaybackEntry(t *testing.T) {
	c := newAPIClient("https://site.example", "user")
	var calls atomic.Int32
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Path != playRecordsPath || r.URL.Query().Get("key") != "cms+a+b" {
			t.Error(r.URL)
		}
		// Legacy servers ignore the query and include other videos.
		return updateResponse(200, `{"cms+other":{"index":10},"cms+a+b":{"index":2,"play_time":12.5}}`), nil
	})
	e, err := c.playbackEntry(t.Context(), "cms", "a+b", false)
	if err != nil || e.Source != "cms" || e.ID != "a+b" || e.Index != 2 || e.resumeSeconds() != 12 {
		t.Fatal(e, err)
	}
	c.scope = &sourceScope{}
	keys := []string{"cms"}
	c.scope.keys.Store(&keys)
	for _, special := range []bool{false, true} {
		e, err = c.playbackEntry(t.Context(), "cms", "a+b", special)
		if err != nil || e.Index != 0 || calls.Load() != 1 {
			t.Fatal("scope mismatch", e, err)
		}
	}
}

func TestCatalogCardMetadata(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "user")
		card := doubanInfo{Title: "同名剧", Year: "2026"}
		c.rememberCatalogCard("1", card, false)
		if v := c.catalogCards["1"]; v.data.Title != card.Title || v.full {
			t.Fatal(v)
		}
		full := card
		full.Intro = "详细简介"
		c.rememberCatalogCard("1", full, true)
		c.rememberCatalogCard("1", card, false)
		if v := c.catalogCards["1"]; !v.full || v.data.Intro != full.Intro {
			t.Fatal(v)
		}
		time.Sleep(16 * time.Minute)
		c.rememberCatalogCard("1", card, false)
		if c.catalogCards["1"].full {
			t.Fatal("stale details")
		}
	})
}

func TestPlayFromDirectSearchWhileBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "user")
		c.direct = newDirectCatalog()
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/api/search/plan" {
				t.Error("unexpected server call", r.URL)
			}
			return updateResponse(200, directFixture), nil
		})
		var hits atomic.Int32
		c.direct.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
			hits.Add(1)
			return updateResponse(200, cmsFixture), nil
		})
		items, err := c.search(t.Context(), "剧")
		if err != nil || len(items) != 1 {
			t.Fatal(items, err)
		}
		item := items[0]
		c.setToken("")
		if _, ok := c.takeSearchEpisode(item, 0); ok {
			t.Fatal("reused after sign-out")
		}
		c.setToken("user")
		if _, ok := c.takeSearchEpisode(item, 0); ok {
			t.Fatal("reused a previous session's search after login")
		}
		// Sign-out discards the source plan and all cached episode URLs.
		items, err = c.search(t.Context(), "剧")
		if err != nil || len(items) != 1 || hits.Load() != 2 {
			t.Fatal("fresh search after login", items, err, hits.Load())
		}
		item = items[0]
		cancelled, stop := context.WithCancel(t.Context())
		stop()
		if _, err := c.episodeDetails(cancelled, item, 0); err != context.Canceled {
			t.Fatal("cancelled playback consumed the cache")
		}
		for range cap(c.direct.slots) {
			c.direct.slots <- struct{}{}
		}
		wrong := item
		wrong.Year = "2024"
		if _, ok := c.takeSearchEpisode(wrong, 0); ok {
			t.Fatal("conflicting year")
		}
		if _, ok := c.takeSearchEpisode(item, 2); ok {
			t.Fatal("missing episode")
		}
		start := time.Now()
		for want := int32(2); want <= 3; want++ {
			d, err := c.episodeDetails(t.Context(), item, 0)
			if err != nil || !hasPlaybackEpisode(d, 0) || hits.Load() != want || time.Since(start) != 0 {
				t.Fatal(d, err, hits.Load(), time.Since(start))
			}
		}
	})
}

func TestDirectSearchFirstPlayPerTitle(t *testing.T) {
	c := newAPIClient("https://site.example", "user")
	c.direct = newDirectCatalog()
	p := c.installPlanLocked(largePlan(1))
	var hits atomic.Int32
	c.direct.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
		hits.Add(1)
		return updateResponse(200, `{"list":[
			{"vod_id":"1","vod_name":"电影甲","vod_year":2025,"vod_play_url":"1$https://cdn.example/a.mp4"},
			{"vod_id":"2","vod_name":"电影乙","vod_year":2026,"vod_play_url":"1$https://cdn.example/b.mp4"}
		]}`), nil
	})
	for _, query := range []string{"电影", "电影2"} {
		items, err := c.direct.lookup(t.Context(), p, p.Sources[0], "wd", query, false)
		if err != nil || len(items) != 2 {
			t.Fatal(err, len(items))
		}
	}
	items, err := c.direct.lookup(t.Context(), p, p.Sources[0], "wd", "电影", false)
	if err != nil || len(items) != 2 {
		t.Fatal(err, len(items))
	}
	for _, item := range items {
		detail, err := c.episodeDetails(t.Context(), item, 0)
		if err != nil || detail.ID != item.ID || hits.Load() != 2 {
			t.Fatal("additional detail request", item.ID, hits.Load(), err)
		}
		if _, ok := c.takeSearchEpisode(item, 0); ok {
			t.Fatal("duplicate hit reused")
		}
	}
}

func TestExpiredSearchDoesNotBypassRefresh(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "user")
		c.direct = newDirectCatalog()
		c.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) { return updateResponse(200, directFixture), nil })
		c.direct.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) { return updateResponse(200, cmsFixture), nil })
		items, err := c.search(t.Context(), "剧")
		if err != nil || len(items) != 1 {
			t.Fatal(items, err)
		}
		time.Sleep(16 * time.Second)
		if _, ok := c.takeSearchEpisode(items[0], 0); ok {
			t.Fatal("expired search result was reused")
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.episodeDetails(ctx, items[0], 0); err == nil {
			t.Fatal("cancelled request")
		}
	})
}
