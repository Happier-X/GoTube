package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

func TestShortDramaAPIAndPlayback(t *testing.T) {
	client := newAPIClient("https://site.example", "token")
	var calls []string
	client.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls = append(calls, req.URL.RequestURI())
		if req.URL.Path != "/api/short-drama" {
			t.Fatalf("unexpected path %s", req.URL.Path)
		}
		q := req.URL.Query()
		switch q.Get("action") {
		case "detail":
			if q.Get("provider") != "dongpian" || q.Get("id") != "abc" {
				t.Fatalf("detail query %v", q)
			}
			return updateResponse(200, `{"code":200,"data":{"id":"abc","provider":"dongpian","title":"短剧甲","episodeCount":2,"subtitle":"连载中","episodes":[{"id":"e1","number":1,"token":"t1"},{"id":"e2","number":2,"title":"重逢","token":"t2"}]}}`), nil
		case "playback":
			if (q.Get("token") != "t1" && q.Get("token") != "t2") || q.Get("id") != "abc" {
				t.Fatalf("playback query %v", q)
			}
			url := "https://cdn.example/1.mp4"
			if q.Get("token") == "t2" {
				url = "https://cdn.example/2.mp4"
			}
			return updateResponse(200, `{"code":200,"data":{"url":"`+url+`","kind":"mp4"}}`), nil
		case "filter":
			if q.Get("provider") != "dongpian" || q.Get("area") != "日本" || q.Get("year") != "2025" || q.Get("sort") != "heat_desc" || q.Get("cursor") != "2" {
				t.Fatalf("filter query %v", q)
			}
			return updateResponse(200, `{"code":200,"data":{"items":[{"id":"next","title":"下一部","provider":"dongpian"}],"hasMore":true,"cursor":"3"}}`), nil
		}
		return updateResponse(404, "{}"), nil
	})}

	detail, err := client.detail(t.Context(), shortDramaSource, "dongpian:abc", false)
	if err != nil || detail.Title != "短剧甲" || len(detail.Episodes) != 2 || !detail.short || detail.ID != "dongpian:abc" {
		t.Fatalf("detail = %+v, %v", detail, err)
	}
	item, err := client.shortDramaEpisode(t.Context(), searchResult{short: true, Source: shortDramaSource, ID: "dongpian:abc"}, 1)
	if err != nil || len(item.Episodes) != 2 || item.Episodes[1] != "https://cdn.example/2.mp4" || item.EpisodeTitles[1] != "重逢" {
		t.Fatalf("episode = %+v, %v", item, err)
	}
	page, err := client.shortDramaPage(t.Context(), "filter", "dongpian", "", "日本", "2025", "heat_desc", "2")
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "next" || page.Cursor != "3" || !page.HasMore {
		t.Fatalf("page = %+v, %v", page, err)
	}
	if len(calls) != 3 || !strings.Contains(calls[0], "action=detail") || !strings.Contains(calls[1], "action=playback") || !strings.Contains(calls[2], "cursor=2") {
		t.Fatal(calls)
	}
	for _, tc := range []struct{ provider, mode, query, want string }{
		{"dongpian", "feed", "", "filter"},
		{"dongpian", "feed", "abc", "search"},
		{"hongguo", "rank", "", "rank"},
		{"hongguo", "feed", "", "feed"},
	} {
		if got := shortDramaAction(tc.provider, tc.mode, tc.query); got != tc.want {
			t.Fatalf("action=%s want=%s", got, tc.want)
		}
	}
	if provider, raw := splitShortDramaID("hongguo:42"); provider != "hongguo" || raw != "42" {
		t.Fatal(provider, raw)
	}
	if provider, raw := splitShortDramaID("raw"); provider != "dongpian" || raw != "raw" {
		t.Fatal(provider, raw)
	}
	resolved, err := client.episodeDetails(t.Context(), searchResult{short: true, Source: shortDramaSource, ID: "dongpian:abc"}, 0)
	if err != nil || resolved.Episodes[0] != "https://cdn.example/1.mp4" || len(calls) != 4 {
		t.Fatalf("episodeDetails = %+v, %v, calls=%v", resolved, err, calls)
	}
}

func TestShortDramaErrorEnvelope(t *testing.T) {
	client := newAPIClient("https://site.example", "")
	client.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Query().Get("action") != "status" {
			t.Fatalf("unexpected %s", req.URL.RequestURI())
		}
		return updateResponse(200, `{"code":500,"error":"短剧数据源暂时限制了匿名访问"}`), nil
	})}
	if _, err := client.shortDramaStatus(context.Background()); err == nil || !strings.Contains(err.Error(), "匿名访问") {
		t.Fatal(err)
	}
}

func TestPickDoubanSource(t *testing.T) {
	items := []searchResult{
		{Title: "别名", Source: "b", ID: "1", Year: "2025", Episodes: []string{"a"}},
		{Title: "同名 影片", Source: "c", ID: "2", Year: "2024", Episodes: []string{"a"}},
		{Title: "同名影片", Source: "a", ID: "3", Year: "2025", Episodes: []string{"a"}},
	}
	got, ok := pickDoubanSource(items, "同名影片", "2025")
	if !ok || got.Source != "a" || got.ID != "3" {
		t.Fatalf("pick = %+v, %v", got, ok)
	}
	if _, ok := pickDoubanSource(items, "完全不存在", "2024"); ok {
		t.Fatal("matched unrelated title")
	}
}
