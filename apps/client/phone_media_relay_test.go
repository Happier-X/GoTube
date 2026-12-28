package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSplitInlineHeaders(t *testing.T) {
	raw, h := splitInlineHeaders("https://cdn.example.com/a.m3u8@Referer=https://site.example/@User-Agent=Mozilla/5.0")
	if raw != "https://cdn.example.com/a.m3u8" || h["Referer"] != "https://site.example/" || h["User-Agent"] != "Mozilla/5.0" {
		t.Fatal(raw, h)
	}
	raw, h = splitInlineHeaders("https://cdn.example.com/a.m3u8?token=a@b")
	if raw != "https://cdn.example.com/a.m3u8?token=a@b" || len(h) != 0 {
		t.Fatal(raw, h)
	}
}

func TestPreparePlayableMediaUsesRelayOnlyWhenNeeded(t *testing.T) {
	orig := mediaRelayWrap
	defer func() { mediaRelayWrap = orig }()
	calls := 0
	mediaRelayWrap = func(ctx context.Context, raw string, headers map[string]string) (string, error) {
		calls++
		if raw != "http://cdn.example.com/a.mp4" || headers["Referer"] != "https://ref.example/" {
			t.Fatal(raw, headers)
		}
		return "http://127.0.0.1:43210/m/abc", nil
	}
	c := &apiClient{}
	direct, err := c.preparePlayableMedia(context.Background(), "https://cdn.example.com/a.m3u8", nil)
	if err != nil || direct != "https://cdn.example.com/a.m3u8" || calls != 0 {
		t.Fatal(direct, err, calls)
	}
	wrapped, err := c.preparePlayableMedia(context.Background(), "http://cdn.example.com/a.mp4@Referer=https://ref.example/", nil)
	if err != nil || wrapped != "http://127.0.0.1:43210/m/abc" || calls != 1 {
		t.Fatal(wrapped, err, calls)
	}
	again, err := c.preparePlayableMedia(context.Background(), wrapped, nil)
	if err != nil || again != wrapped || calls != 1 {
		t.Fatal("relay must be idempotent", again, err, calls)
	}
}

func TestJSONParseEpisodeMatchingAndNestedData(t *testing.T) {
	origGet := jsonParseGet
	defer func() { jsonParseGet = origGet }()
	var asked string
	jsonParseGet = func(ctx context.Context, endpoint string, headers map[string]string) ([]byte, error) {
		asked = endpoint
		if headers["Referer"] != "https://parse.example/" {
			t.Fatal(headers)
		}
		return []byte("{\"code\":200,\"data\":{\"url\":\"https://media.example/out/index.m3u8\",\"header\":{\"Referer\":\"https://cdn.example/\"}}}"), nil
	}
	c := &apiClient{}
	parses := []boxParse{
		{Type: 1, URL: "https://parse.example/json", Flags: []string{"qq"}, Headers: map[string]string{"Referer": "https://parse.example/"}},
		{Type: 1, URL: "https://other.example/json", Flags: []string{"youku"}},
	}
	got, h := c.jsonParseEpisode(context.Background(), "https://page.example/play/1", "qq", "", parses, map[string]string{"User-Agent": "UA"})
	if got != "https://media.example/out/index.m3u8" || h["Referer"] != "https://cdn.example/" || h["User-Agent"] != "UA" {
		t.Fatal(got, h)
	}
	if !strings.Contains(asked, "url=https%3A%2F%2Fpage.example%2Fplay%2F1") {
		t.Fatal(asked)
	}
}

func TestSpiderMediaParsesPageURLThroughJSONRule(t *testing.T) {
	origWrap, origGet := mediaRelayWrap, jsonParseGet
	defer func() { mediaRelayWrap, jsonParseGet = origWrap, origGet }()
	jsonParseGet = func(ctx context.Context, endpoint string, headers map[string]string) ([]byte, error) {
		return []byte("{\"url\":\"http://cdn.example.com/video.m3u8\",\"header\":{\"Referer\":\"https://cdn.example/\"}}"), nil
	}
	var wrappedURL string
	var wrappedHeaders map[string]string
	mediaRelayWrap = func(ctx context.Context, raw string, headers map[string]string) (string, error) {
		wrappedURL, wrappedHeaders = raw, headers
		return "http://127.0.0.1:40000/m/hash", nil
	}
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	c.direct.runSpider = func(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
		return "{\"parse\":1,\"url\":\"https://page.example/watch/1\"}", nil
	}
	plan := &cmsPlan{Version: 1, Sources: []cmsSite{{
		Key:    "tb_jar_0123456789abcdefabcd",
		Plugin: &phoneSpider{Jar: "https://example.org/a.jar", SHA256: strings.Repeat("a", 64), Spider: "Test", Hosts: []string{"media.example"}},
		Parses: []boxParse{{Type: 1, URL: "https://parse.example/api"}},
	}}}
	s := plan.Sources[0]
	c.direct.plan = plan
	c.direct.expires = time.Now().Add(time.Minute)
	out, err := c.spiderMedia(context.Background(), plan, s, spiderEpisode{flag: "line", id: "item-1"})
	if err != nil || out != "http://127.0.0.1:40000/m/hash" {
		t.Fatal(out, err)
	}
	if wrappedURL != "http://cdn.example.com/video.m3u8" || wrappedHeaders["Referer"] != "https://cdn.example/" {
		t.Fatal(wrappedURL, wrappedHeaders)
	}
}

func TestSpiderMediaFallsBackWhenJSONParseFails(t *testing.T) {
	origGet := jsonParseGet
	defer func() { jsonParseGet = origGet }()
	jsonParseGet = func(ctx context.Context, endpoint string, headers map[string]string) ([]byte, error) {
		return nil, errors.New("parser down")
	}
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	c.direct.runSpider = func(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
		return "{\"parse\":1,\"url\":\"https://page.example/watch/1\"}", nil
	}
	plan := &cmsPlan{Version: 1, Sources: []cmsSite{{
		Key:    "tb_jar_0123456789abcdefabcd",
		Plugin: &phoneSpider{Jar: "https://example.org/a.jar", SHA256: strings.Repeat("a", 64), Spider: "Test", Hosts: []string{"media.example"}},
		Parses: []boxParse{{Type: 1, URL: "https://parse.example/api"}},
	}}}
	c.direct.plan = plan
	_, err := c.spiderMedia(context.Background(), plan, plan.Sources[0], spiderEpisode{flag: "line", id: "item-1"})
	if !errors.Is(err, spiderIssue("play")) {
		t.Fatal(err)
	}
}
