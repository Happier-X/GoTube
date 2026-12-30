package main

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

const directFixture = `{"version":1,"sources":[{"key":"public","name":"公开","api":"https://a.example/api.php/provide/vod","weight":10}],"pages":2,"blocked":["隐藏"],"server":false}`
const cmsFixture = `{"pagecount":"1","list":[{"vod_id":1234567890123456789,"vod_name":"剧","vod_year":2026,"vod_play_url":"1$https://cdn.example/one.mp4?sig=1#2$https://cdn.example/two.m3u8"},{"vod_id":2,"vod_name":"filtered","type_name":"隐藏类别","vod_play_url":"1$https://cdn.example/other.m3u8"}]}`

func TestMobileBootstrapSkipsLayoutAndPlan(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct, c.scope = newDirectCatalog(), &sourceScope{}
	var calls atomic.Int32
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Path != "/api/server-config" || r.URL.Query().Get("mobile") != "1" || r.URL.Query().Get("direct") != "1" {
			t.Error(r.URL)
		}
		return updateResponse(200, `{"SiteName":"GoTube","Mobile":{"Voice":"server-only","Special":["hidden"],"Categories":[{"type":"tv","query":"剧"},{"type":"movie","query":" "}],"Plan":`+directFixture+`}}`), nil
	})
	c.direct.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
		return updateResponse(200, cmsFixture), nil
	})
	for range 2 {
		if err := c.scope.load(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	if home := c.scope.home.Load(); home == nil || home.SiteName != "GoTube" || len(c.scope.categories) != 1 || !c.scope.special("hidden") || !c.scope.relayOnly.Load() {
		t.Fatal("incomplete configuration", home)
	}
	if _, err := c.detail(t.Context(), "public", "1234567890123456789", true); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestMobileBootstrapLegacyIgnoresLegacyDirectSetting(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct, c.scope = newDirectCatalog(), &sourceScope{}
	store := &deviceStore{dir: t.TempDir()}
	if err := store.saveSettings(settings{DisableDirectCMS: true}); err != nil {
		t.Fatal(err)
	}
	c.playbackSettings = store
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/" {
			return updateResponse(200, `<head><script>window.RUNTIME_CONFIG = {"SPECIAL_SOURCE_APIS":["hidden"]};</script></head>`), nil
		}
		if r.URL.Path == "/api/server-config" {
			if !r.URL.Query().Has("direct") || r.URL.Query().Get("spider") != "1" {
				t.Error(r.URL)
			}
			return updateResponse(200, `{"SiteName":"Legacy","Mobile":{"Special":["hidden"]}}`), nil
		}
		t.Error(r.URL)
		return updateResponse(404, `{}`), nil
	})
	if err := c.scope.load(t.Context(), c); err != nil || !c.scope.special("hidden") || c.scope.home.Load().SiteName != "Legacy" || !c.directEnabled() {
		t.Fatal("legacy bootstrap", err)
	}
}

func TestCatalogFromDottedSiteWithoutSearchEpisodes(t *testing.T) {
	c := newAPIClient("https://site.example", "private")
	c.direct = newDirectCatalog()
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/search/plan" || r.URL.Query().Get("dottedKeys") != "1" {
			t.Errorf("unexpected server request %s", r.URL.Path)
			return updateResponse(500, ""), nil
		}
		return updateResponse(200, `{"version":2,"total":1,"revision":"active","sources":[{"key":"video.example","name":"片源","api":"https://a.example/api.php/provide/vod/"}]}`), nil
	})
	c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Host != "a.example" {
			t.Error("unexpected CMS request")
		}
		if r.URL.Query().Get("wd") != "" {
			return updateResponse(200, `{"list":[{"vod_id":8,"vod_name":"山海: 第2季","vod_year":"2026"}]}`), nil
		}
		if r.URL.Query().Get("ids") != "8" {
			t.Error("wrong ID")
		}
		return updateResponse(200, `{"list":[{"vod_id":8,"vod_name":"山海：第2季","vod_year":"2026","vod_play_url":"1$https://cdn.example/1.mp4"}]}`), nil
	})
	target := searchResult{Title: "山海：第2季", Year: "2026", DoubanID: 32}
	var hits []searchResult
	err := c.streamScoped(t.Context(), target.Title, false, func(batch []searchResult) {
		for _, row := range batch {
			if watchCandidate(row, target) {
				hits = append(hits, row)
			}
		}
	})
	best, ok := c.speeds.watchSource(hits, target)
	if err != nil || !ok || best.Source != "video.example" || len(best.Episodes) != 0 {
		t.Fatal(err, hits)
	}
	got := c.resolveAndroid(t.Context(), best, best, 0, false, false)
	if got.problem != "" || got.media != "https://cdn.example/1.mp4" {
		t.Fatal(got.problem, got.media)
	}
	for _, title := range []string{"山海", "山海：第1季", "山海：第2季预告"} {
		best.Title = title
		if watchCandidate(best, target) {
			t.Fatal("unsafe match", title)
		}
	}
}

func TestCMSAlternateEnvelopes(t *testing.T) {
	const row = `{"vod_id":1234567890123456789,"vod_name":"剧","vod_play_url":"正片$https://cdn.example/movie.mp4"}`
	for _, tc := range []struct {
		body  string
		pages int
	}{
		{"\ufeff[" + row + "]", 0},
		{`{"data":[` + row + `],"pagecount":2}`, 2},
		{`{"data":{"list":[null,{"vod_name":[]},` + row + `],"pagecount":"3"}}`, 3},
		{`{"pagecount":4,"data":{"pagecount":7,"list":[` + row + `]}}`, 4},
		{"\ufeff" + `{"list":[` + row + `]}`, 0},
	} {
		items, pages, err := decodeCMS([]byte(tc.body))
		if err != nil || pages != tc.pages || len(items) != 1 || items[0].ID != "1234567890123456789" || !hasPlaybackEpisode(items[0].result(cmsSite{Key: "sample"}), 0) {
			t.Fatal(tc, items, pages, err)
		}
	}
	for _, body := range []string{`[]`, `{"data":[]}`, `{"data":{"list":[]}}`, `{"list":[],"data":[` + row + `]}`} {
		if list, _, err := decodeCMS([]byte(body)); err != nil || len(list) != 0 {
			t.Fatal(body, list, err)
		}
	}
	for _, body := range []string{`[{}`, `[]{}`, `{"data":{"data":[` + row + `]}}`, `{"list":false,"data":[` + row + `]}`, `{"data":[null]}`} {
		if _, _, err := decodeCMS([]byte(body)); err == nil {
			t.Fatal(body)
		}
	}
}

func TestMixedCMSRowsKeepValidSiblings(t *testing.T) {
	data := []byte(`{"pagecount":"2","list":[{"vod_name":["invalid"],"vod_id":1},{"vod_id":1234567890123456789,"vod_name":"剧","vod_play_url":"第1集$https://cdn.example/1.mp4"},{"vod_id":3,"vod_name":"invalid","vod_play_url":{}}]}`)
	items, pages, err := decodeCMS(data)
	if err != nil || pages != 2 || len(items) != 1 || items[0].ID != "1234567890123456789" {
		t.Fatal(items, pages, err)
	}
	site := cmsSite{Key: "video.example"}
	detail := items[0].result(site)
	if !hasPlaybackEpisode(detail, 0) || detail.Episodes[0] != "https://cdn.example/1.mp4" {
		t.Fatal(detail)
	}
	for _, raw := range []string{`{"list":[{"vod_id":1,"vod_name":{}}]}`, `{"list":"not an array"}`, `{"list":[`} {
		if _, _, err := decodeCMS([]byte(raw)); err == nil {
			t.Fatal("invalid response accepted", raw)
		}
	}
}

func TestDirectSearchAndPlayback(t *testing.T) {
	c := newAPIClient("https://site.example", "private")
	c.direct = newDirectCatalog()
	var server, cms atomic.Int32
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		server.Add(1)
		if r.URL.Path != "/api/search/plan" || r.Header.Get("Authorization") != "Bearer private" {
			t.Error(r.URL)
		}
		return updateResponse(200, directFixture), nil
	})
	c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		cms.Add(1)
		if r.URL.Host != "a.example" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Query().Get("ac") != "videolist" {
			t.Error("credentials or request", r.URL)
		}
		return updateResponse(200, cmsFixture), nil
	})
	var hits []searchResult
	err := c.streamSearch(t.Context(), "剧", false, func(batch []searchResult) { hits = append(hits, batch...) })
	if err != nil || len(hits) != 1 || hits[0].ID != "1234567890123456789" || hits[0].Weight != 10 || hits[0].Year != "2026" {
		t.Fatal(err, hits)
	}
	hits[0].Episodes[0] = "changed"
	repeated, err := c.search(t.Context(), "剧")
	if err != nil || len(repeated) != 1 || repeated[0].Episodes[0] != "https://cdn.example/one.mp4?sig=1" {
		t.Fatal(err, repeated)
	}
	for _, fresh := range []bool{false, false, true, true} {
		detail, err := c.detail(t.Context(), "public", hits[0].ID, fresh)
		if err != nil || len(detail.Episodes) != 2 {
			t.Fatal(err, detail)
		}
	}
	if server.Load() != 1 || cms.Load() != 3 {
		t.Fatal(server.Load(), cms.Load())
	}
}

func TestDirectSearchSelectiveRetry(t *testing.T) {
	c := newAPIClient("https://site.example", "token")
	c.direct = newDirectCatalog()
	var regular, retries, failed atomic.Int32
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/search/plan" {
			return updateResponse(200, `{"version":1,"server":true,"sources":[{"key":"a","api":"https://a.example/api.php/provide/vod/"},{"key":"b","api":"https://b.example/api/provide/vod"}]}`), nil
		}
		q := r.URL.Query()
		switch {
		case q.Get("retryLocal") == "b" && q.Get("local") == "":
			retries.Add(1)
			return updateResponse(200, `{"results":[{"id":"2","source":"b"}]}`), nil
		case q.Get("local") == "a,b" && q.Get("retryLocal") == "":
			regular.Add(1)
			return updateResponse(200, `{"results":[{"id":"3","source":"server"}]}`), nil
		default:
			t.Error("unscoped fallback", r.URL)
			return updateResponse(500, ""), nil
		}
	})
	c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "b.example" {
			failed.Add(1)
			return updateResponse(503, ""), nil
		}
		return updateResponse(200, `{"list":[]}`), nil
	})
	for _, q := range []string{"first", "second"} {
		got, err := c.search(t.Context(), q)
		if err != nil || len(got) != 2 {
			t.Fatal(err, got)
		}
	}
	if failed.Load() != 1 || regular.Load() != 2 || retries.Load() != 2 {
		t.Fatal(failed.Load(), regular.Load(), retries.Load())
	}
}
func TestDirectAutoEnabledWithLegacyServer(t *testing.T) {
	c := newAPIClient("https://site.example", "token")
	c.direct = newDirectCatalog()
	store := &deviceStore{dir: t.TempDir()}
	c.playbackSettings = store
	var plans atomic.Int32
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/search/plan" {
			plans.Add(1)
			return updateResponse(404, ""), nil
		}
		if r.URL.Path != "/api/search" || r.URL.Query().Has("local") {
			t.Error(r.URL)
		}
		return updateResponse(200, `{"results":[]}`), nil
	})
	for i := range 3 {
		if _, err := c.search(t.Context(), "query"); err != nil || plans.Load() != int32(min(i+1, 1)) {
			t.Fatal(err, plans.Load())
		}
	}
}
func TestDirectXMLAndAddressChecks(t *testing.T) {
	for _, host := range []string{"127.0.0.1:443", "10.1.2.3:443", "[::ffff:192.168.1.1]:443", "[fe80::1]:443", "169.254.169.254:443", "100.64.0.1:443", "8.8.8.8:80"} {
		if publicCMSAddress(host) {
			t.Fatal(host)
		}
	}
	if !publicCMSAddress("8.8.8.8:443") {
		t.Fatal("public address rejected")
	}
	list, _, err := decodeCMS([]byte(`<rss><list><video><id>/test?id=1</id><name>剧</name><dl><dd flag="hls"><![CDATA[正片$https://cdn.example/movie.m3u8]]></dd></dl></video></list></rss>`))
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	item := list[0].result(cmsSite{Key: "tb_xml_00000000000000000000"})
	if !strings.HasPrefix(item.ID, "tb64_") || len(item.Episodes) != 1 || item.EpisodeTitles[0] != "正片" {
		t.Fatal(item)
	}
}

func TestDirectCancelNoRetry(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/search/plan" {
			t.Error("unexpected retry", r.URL)
		}
		return updateResponse(200, directFixture), nil
	})
	c.direct.http.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) { cancel(); return nil, context.Canceled })
	if _, err := c.search(ctx, "cancel"); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestDirectMixedStream(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/search/plan" {
			return updateResponse(200, strings.Replace(directFixture, "false", "true", 1)), nil
		}
		if r.URL.Path != "/api/search/ws" || r.URL.Query().Get("local") != "public" {
			t.Error(r.URL)
		}
		res := updateResponse(200, `data: {"type":"source_result","results":[{"source":"server","id":"2"}]}
data: {"type":"complete"}
`)
		res.Header.Set("Content-Type", "text/event-stream")
		return res, nil
	})
	c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) { return updateResponse(200, cmsFixture), nil })
	sources := map[string]int{}
	err := c.streamSearch(t.Context(), "剧", false, func(items []searchResult) {
		for _, item := range items {
			sources[item.Source]++
		}
	})
	if err != nil || sources["public"] != 1 || sources["server"] != 1 {
		t.Fatal(err, sources)
	}
}

func TestSlowDirectStartsSameSourceFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		c.direct = newDirectCatalog()
		stopped := make(chan struct{})
		start := time.Now()
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/search/plan" {
				return updateResponse(200, directFixture), nil
			}
			if r.URL.Path != "/api/source-detail" || r.URL.Query().Get("source") != "public" {
				t.Error(r.URL)
			}
			return playable("ok"), nil
		})
		c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			close(stopped)
			return nil, r.Context().Err()
		})
		item, err := c.detail(t.Context(), "public", "1", true)
		if err != nil || time.Since(start) != cmsHeadStart || len(item.Episodes) != 2 {
			t.Fatal(item, err, time.Since(start))
		}
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("direct request left running")
		}
	})
}

func TestColdPlanSharesPlaybackBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		c.direct = newDirectCatalog()
		start := time.Now()
		var plans, server, direct atomic.Int32
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/api/search/plan":
				plans.Add(1)
				select {
				case <-time.After(time.Second):
					return updateResponse(200, directFixture), nil
				case <-r.Context().Done():
					return nil, r.Context().Err()
				}
			case "/api/source-detail":
				server.Add(1)
				if time.Since(start) != cmsHeadStart || r.URL.Query().Get("source") != "public" {
					t.Error("late or incorrect fallback", time.Since(start), r.URL)
				}
				return playable("server"), nil
			}
			t.Error("unexpected call", r.URL)
			return updateResponse(404, ""), nil
		})
		c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			direct.Add(1)
			return updateResponse(200, cmsFixture), nil
		})
		item := searchResult{Source: "public", ID: "1234567890123456789"}
		d, err := c.episodeDetails(t.Context(), item, 1)
		if err != nil || time.Since(start) != cmsHeadStart || !hasPlaybackEpisode(d, 1) || !strings.HasSuffix(d.Episodes[1], "/server") {
			t.Fatal(d, err, time.Since(start))
		}
		// A second tap can join the unfinished plan. The first tap must
		// not make a late CMS request after its server response won.
		d, err = c.episodeDetails(t.Context(), item, 1)
		synctest.Wait()
		if err != nil || !hasPlaybackEpisode(d, 1) || time.Since(start) != time.Second || plans.Load() != 1 || direct.Load() != 1 || server.Load() != 1 {
			t.Fatal(err, time.Since(start), plans.Load(), direct.Load(), server.Load())
		}
	})
}

func TestDetailRaceRequiresSelectedEpisode(t *testing.T) {
	for _, incomplete := range []string{"direct", "server"} {
		t.Run(incomplete, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := newAPIClient("https://site.example", "test")
				c.direct = newDirectCatalog()
				var calls atomic.Int32
				c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
					if r.URL.Path == "/api/search/plan" {
						return updateResponse(200, directFixture), nil
					}
					calls.Add(1)
					if incomplete == "server" {
						return updateResponse(200, `{"episodes":["https://cdn.example/first"," "]}`), nil
					}
					return playable("second"), nil
				})
				c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
					if incomplete == "direct" {
						return updateResponse(200, strings.Replace(cmsFixture, "#2$https://cdn.example/two.m3u8", "", 1)), nil
					}
					time.Sleep(cmsHeadStart + time.Millisecond)
					return updateResponse(200, cmsFixture), nil
				})
				start := time.Now()
				item := searchResult{Source: "public", ID: "1234567890123456789"}
				d, err := c.episodeDetails(t.Context(), item, 1)
				if err != nil || !hasPlaybackEpisode(d, 1) || calls.Load() != 1 {
					t.Fatal(d, err, calls.Load())
				}
				if incomplete == "direct" && time.Since(start) != 0 {
					t.Fatal("missing episode should trigger immediate fallback")
				}
			})
		})
	}
}

func TestSlowPlanAndLookupShareOneTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		c.direct = newDirectCatalog()
		start := time.Now()
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/api/search/plan" {
				time.Sleep(500 * time.Millisecond)
				return updateResponse(200, directFixture), nil
			}
			if r.URL.Path != "/api/source-detail" || time.Since(start) != cmsHeadStart {
				t.Error("unexpected request timing", r.URL, time.Since(start))
			}
			return playable("same-source"), nil
		})
		var cancelled atomic.Bool
		c.direct.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			cancelled.Store(true)
			return nil, r.Context().Err()
		})
		_, err := c.detail(t.Context(), "public", "1", true)
		synctest.Wait()
		if err != nil || time.Since(start) != cmsHeadStart || !cancelled.Load() {
			t.Fatal(err, time.Since(start), cancelled.Load())
		}
	})
}
