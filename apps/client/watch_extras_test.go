package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestWatchConfig(t *testing.T) {
	var cfg androidHomeConfig
	if err := json.Unmarshal([]byte(`{"RecommendationDataSource":"Mixed","EnableComments":true,"AIEnabled":true,"AIEnableComments":true}`), &cfg); err != nil || !cfg.AIEnabled || !cfg.AIEnableComments || !cfg.EnableComments || cfg.RecommendationDataSource != "Mixed" {
		t.Fatal(cfg, err)
	}
	const douban = "/api/douban-recommendations?id=7"
	const tmdb = "/api/tmdb-recommendations?title=A+%26+B"
	for _, tc := range []struct {
		source  string
		enabled bool
		id      int64
		want    []string
	}{
		{"Mixed", true, 7, []string{douban, tmdb}}, {"", true, 7, []string{douban, tmdb}}, {"Mixed", false, 7, []string{tmdb}}, {"Mixed", true, 0, []string{tmdb}},
		{"TMDB", true, 7, []string{tmdb}}, {"Douban", true, 7, []string{douban}}, {"Douban", false, 7, nil}, {"Douban", true, 0, nil},
	} {
		cfg.RecommendationDataSource = tc.source
		cfg.EnableComments = tc.enabled
		if got := cfg.recommendationPaths(&searchResult{Title: "A & B", DoubanID: tc.id}); !slices.Equal(got, tc.want) {
			t.Errorf("%+v got %v", tc, got)
		}
	}
}

func TestWatchMixedFallback(t *testing.T) {
	cfg := androidHomeConfig{EnableComments: true, RecommendationDataSource: "Mixed"}
	paths := cfg.recommendationPaths(&searchResult{Title: "A", DoubanID: 7})
	for _, tc := range []struct {
		status     int
		body, want string
		calls      int
	}{
		{200, `{"recommendations":[{"title":"豆瓣"}]}`, "豆瓣", 1},
		{200, `{"recommendations":[]}`, "TMDB", 2},
		{503, `{"error":"失败"}`, "TMDB", 2},
	} {
		c := newAPIClient("https://site.example", "")
		calls := 0
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.RequestURI() != paths[calls] {
				t.Fatal(r.URL)
			}
			calls++
			status, body := tc.status, tc.body
			if calls == 2 {
				status, body = 200, `{"recommendations":[{"title":"TMDB"}]}`
			}
			return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		got, err := c.watchRecommendations(t.Context(), paths)
		if err != nil || calls != tc.calls || !slices.Equal(got, []string{tc.want}) {
			t.Fatal(got, err, calls)
		}
	}
}

func TestWatchAIComments(t *testing.T) {
	c := newAPIClient("https://site.example", "")
	body := `   {"comments":[{"userName":"用户","rating":4,"time":"今天","content":"好看","votes":5}]} `
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		deadline, _ := r.Context().Deadline()
		if time.Until(deadline) < time.Minute || r.Method != "GET" || r.URL.RequestURI() != "/api/ai-comments?name=A+%26+B&count=10" {
			t.Fatal(r.URL, deadline)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	got, err := c.aiComments(t.Context(), "A & B")
	if err != nil || len(got) != 1 || got[0].Votes != 5 || got[0].Rating == nil || *got[0].Rating != 4 || c.http.Timeout != 20*time.Second {
		t.Fatal(got, err)
	}
	body = `   {"error":"生成失败"}`
	if _, err := c.aiComments(t.Context(), "A & B"); err == nil || err.Error() != "生成失败" {
		t.Fatal(err)
	}
}

func TestCommentRuleRoundTrip(t *testing.T) {
	const payload = `{"rules":[{"keyword":"a+","type":"regex","enabled":true,"id":"web-7"},{"keyword":"b","type":"normal","enabled":false}]}`
	var cfg commentConfig
	if err := json.Unmarshal([]byte(payload), &cfg); err != nil {
		t.Fatal(err)
	}
	if data, err := json.Marshal(cfg); err != nil || string(data) != payload {
		t.Fatal(string(data), err)
	}
	track := commentTrack{raw: ui.NewSignalFunc([]timedComment(nil), nil), visible: ui.NewSignalFunc([]timedComment(nil), nil)}
	batch := commentBatch{[]timedComment{{1, "aaa"}, {2, "b"}}, cfg.Rules}
	track.load(batch)
	if len(track.visible.Peek()) != 1 || track.visible.Peek()[0].Text != "b" {
		t.Fatal(track.visible.Peek())
	}
	track.saved = []commentRule{}
	track.apply(track.saved)
	if len(track.visible.Peek()) != 2 {
		t.Fatal("删除规则后未恢复原始弹幕")
	}
	track.load(batch)
	if len(track.visible.Peek()) != 2 {
		t.Fatal("旧响应覆盖已保存规则")
	}
	if data, _ := json.Marshal(commentConfig{Rules: track.saved}); string(data) != `{"rules":[]}` {
		t.Fatal(string(data))
	}
}
