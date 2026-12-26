package main

import (
	"net/http"
	"testing"
)

func TestTVBoxDramaRecommendations(t *testing.T) {
	client := newAPIClient("https://site.example", "token")
	calls := 0
	client.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.URL.Path != "/api/duanju/recommends" {
			t.Fatalf("unexpected endpoint %v", req.URL)
		}
		return updateResponse(200, "{\"code\":200,\"data\":[{\"source\":\"migrated\",\"id\":\"123\",\"title\":\"短剧\"},{\"source\":\"short-drama\",\"id\":\"x\"}]}"), nil
	})}
	a := &app{}
	entries, err := a.homeHotSectionFetch(t.Context(), client, homeSection{id: "hotDuanju"})
	if err != nil || len(entries) != 1 || entries[0].short.Source != "migrated" || entries[0].short.ID != "123" || !entries[0].short.short {
		t.Fatal(entries, err)
	}
	if _, err := client.detail(t.Context(), shortDramaSource, "old:1", false); err == nil || calls != 1 {
		t.Fatal("retired source was contacted")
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
