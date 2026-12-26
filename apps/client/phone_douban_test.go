package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestPhoneDoubanDirect(t *testing.T) {
	c := newAPIClient("https://site.example", "private")
	c.direct = newDirectCatalog()
	var calls atomic.Int32
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		t.Error("unexpected site call", r.URL)
		return updateResponse(500, ""), nil
	})
	c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Scheme != "https" || r.URL.Host != "m.douban.com" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected destination or credentials")
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/rexxar/api/v2/subject/recent_hot/tv":
			if q.Get("start") != "24" || q.Get("limit") != "24" || q.Get("category") != "tv" || q.Get("type") != "tv_documentary" {
				t.Error(q)
			}
			return updateResponse(200, `{"items":[{"id":"42","title":"纪录片","card_subtitle":"2026 / 中国","pic":{"normal":"small","large":"big"},"rating":{"value":8}}]}`), nil
		case "/rexxar/api/v2/tv/recommend":
			var selected map[string]string
			if json.Unmarshal([]byte(q.Get("selected_categories")), &selected) != nil || selected["类型"] != "动画" || selected["形式"] != "电视剧" || selected["地区"] != "日本" || q.Get("tags") != "动画,喜剧,日本,2025" || q.Get("sort") != "U" || q.Get("count") != "25" {
				t.Error(q)
			}
			return updateResponse(200, `{"items":[{"type":"playlist","title":"合辑","id":1},{"type":"tv","title":"剧","id":2,"year":2025,"pic":{"large":"cover"}}]}`), nil
		case "/rexxar/api/v2/subject/42":
			return updateResponse(200, `{"id":42,"title":"纪录片","actors":[{"name":"甲"}]}`), nil
		default:
			t.Error(r.URL)
			return updateResponse(404, ""), nil
		}
	})
	hot, err := c.doubanRecommendations(t.Context(), "tv", "tv", "tv_documentary", 24)
	if err != nil || len(hot) != 1 || hot[0].Year != "2026" || hot[0].Rate != "8.0" || hot[0].Poster != "small" {
		t.Fatal(hot, err)
	}
	query := channelRequest("anime", "喜剧", "日本", "2025", "U", 0)[0]
	for range 2 {
		items, err := c.channelList(t.Context(), query)
		if err != nil || len(items) != 1 || items[0].ID != "2" || items[0].Year != "2025" || items[0].Poster != "cover" {
			t.Fatal(items, err)
		}
	}
	info, err := c.subjectInfo(t.Context(), "42")
	if err != nil || info.Title != "纪录片" || len(info.Actors) != 1 || calls.Load() != 3 {
		t.Fatal(info, err, calls.Load())
	}
	p := doubanRecommendParams(channelRequest("movie", "全部", "全部", "全部", "T", 0)[0])
	if p.Has("sort") || p.Get("selected_categories") != `{"类型":null}` || p.Get("tags") != "" {
		t.Fatal(p)
	}
}

func TestPhoneDoubanBackoffAndConsent(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "private")
		c.direct = newDirectCatalog()
		c.playbackSettings = store
		var local, remote atomic.Int32
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			remote.Add(1)
			if r.URL.Path != "/api/douban/detail" || r.Header.Get("Authorization") != "Bearer private" {
				t.Error(r.URL)
			}
			return updateResponse(200, `{"title":"站点"}`), nil
		})
		c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			local.Add(1)
			return updateResponse(200, `{"id":"41","title":"错误编号"}`), nil
		})
		check := func(id string, want int32) {
			t.Helper()
			got, err := c.subjectInfo(t.Context(), id)
			if err != nil || got.Title != "站点" || local.Load() != want {
				t.Fatal(got, err, local.Load())
			}
		}
		check("../invalid", 0)
		check("42", 1)
		check("42", 1)
		time.Sleep(time.Minute)
		if err := store.saveSettings(settings{DisableDirectCMS: true}); err != nil {
			t.Fatal(err)
		}
		check("42", 1)
		if err := store.saveSettings(settings{}); err != nil {
			t.Fatal(err)
		}
		check("42", 2)
		if remote.Load() != 5 {
			t.Fatal(remote.Load())
		}
	})
}

func TestPhoneDoubanSlowAndCanceled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "private")
		c.direct = newDirectCatalog()
		var stopped, remote atomic.Int32
		c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			stopped.Add(1)
			return nil, r.Context().Err()
		})
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			remote.Add(1)
			if r.URL.Path != "/api/douban/categories" || r.URL.Query().Get("type") != "全部" {
				t.Error(r.URL)
			}
			return updateResponse(200, `{"list":[{"id":"7","title":"电影"}]}`), nil
		})
		start := time.Now()
		items, err := c.doubanRecommendations(t.Context(), "movie", "热门", "全部", 0)
		synctest.Wait()
		if err != nil || len(items) != 1 || time.Since(start) != doubanHeadStart || stopped.Load() != 1 {
			t.Fatal(err, items, time.Since(start), stopped.Load())
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
		defer cancel()
		_, err = c.doubanRecommendations(ctx, "movie", "热门", "全部", 0)
		synctest.Wait()
		if err != context.DeadlineExceeded || stopped.Load() != 2 || remote.Load() != 1 {
			t.Fatal(err, stopped.Load(), remote.Load())
		}
	})
}

func TestPhoneDoubanSiteFailureKeepsDirect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "private")
		c.direct = newDirectCatalog()
		c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			time.Sleep(doubanHeadStart + time.Millisecond)
			return updateResponse(200, `{"id":"42","title":"直连"}`), nil
		})
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			return updateResponse(503, ""), nil
		})
		got, err := c.subjectInfo(t.Context(), "42")
		if err != nil || got.Title != "直连" {
			t.Fatal(got, err)
		}
	})
}
