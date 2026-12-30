package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestColdStartSearchQuery(t *testing.T) {
	saved := settings{LastQuery: "近期剧集"}
	if got := initialSearchQuery(saved, "android"); got != "" {
		t.Fatalf("restored unsubmitted query hides history: %q", got)
	}
	if got := initialSearchQuery(saved, "windows"); got != saved.LastQuery {
		t.Fatalf("desktop query lost: %q", got)
	}
}

func TestSearchStreamTruncatedEvent(t *testing.T) {
	for _, partial := range []bool{false, true} {
		c := newAPIClient("https://site.example", "test")
		calls := 0
		c.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Query().Get("directPlan") != "2" {
				t.Error("lost search scope")
			}
			if req.URL.Path == "/api/search/ws" {
				body := "data:   \n\n"
				if partial {
					body += "data: " + `{"type":"source_result","results":[{"id":"1","source":"a","title":"剧"}]}` + "\n\n"
				}
				resp := updateResponse(200, body+"data: {")
				resp.Header = http.Header{"Content-Type": {"text/event-stream"}}
				return resp, nil
			}
			if req.URL.Path != "/api/search" {
				t.Error(req.URL.Path)
			}
			return updateResponse(200, `{"results":[{"id":"1","source":"b","title":"剧"}]}`), nil
		})}
		var rows []searchResult
		err := c.remoteStream(t.Context(), "剧", false, false, false, "&directPlan=2", func(batch []searchResult) { rows = append(rows, batch...) })
		if len(rows) != 1 || partial && (calls != 1 || rows[0].Source != "a" || !errors.Is(err, errSearchEvent)) ||
			!partial && (calls != 2 || rows[0].Source != "b" || err != nil) {
			t.Fatal(partial, calls, rows, err)
		}
	}
}

func TestReadSearchStream(t *testing.T) {
	input := "data: {\"type\":\"start\"}\n\n" +
		"data: {\"type\":\"source_result\",\"results\":[{\"id\":\"1\",\"source\":\"a\"}]}\n\n" +
		"data: {\"type\":\"source_error\"}\n\n" +
		"data: {\"type\":\"source_result\",\"results\":[{\"id\":\"2\",\"source\":\"b\"}]}\n\n"
	var sources []string
	consume := func(batch []searchResult) { sources = append(sources, batch[0].Source) }
	if err := readSearchStream(strings.NewReader(input+"data: {\"type\":\"complete\"}\n\n"), consume); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sources, ",") != "a,b" {
		t.Fatalf("unexpected result batches: %v", sources)
	}
	if err := readSearchStream(strings.NewReader(input), func([]searchResult) {}); err == nil {
		t.Fatal("expected incomplete stream error")
	}
	if err := readSearchStream(strings.NewReader("data: {\"type\":\"source_error\"}\n\ndata: {\"type\":\"complete\"}\n"), consume); err == nil {
		t.Fatal("expected all-sources failure")
	}
}

func TestResolveRelativeVOD(t *testing.T) {
	client := newAPIClient("https://site.example", "token")
	detail := &searchResult{ProxyMode: true, Episodes: []string{"/api/proxy-m3u8?url=media"}}
	if got := client.vodURL(detail, 0); got != "https://site.example/api/proxy-m3u8?url=media" {
		t.Fatalf("unexpected site media URL: %s", got)
	}
	detail.ProxyMode = false
	detail.Episodes[0] = "//cdn.example/video.m3u8?auth=abc"
	if got := client.vodURL(detail, 0); got != "https://cdn.example/video.m3u8?auth=abc" {
		t.Fatalf("unexpected protocol-relative media URL: %s", got)
	}
}
