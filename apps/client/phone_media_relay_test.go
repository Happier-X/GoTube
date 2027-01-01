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
	mediaRelayWrap = func(ctx context.Context, raw string, headers map[string]string, _ bool) (string, error) {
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
	choices, err := c.jsonParseEpisode(context.Background(), "https://page.example/play/1", "qq", "", parses, map[string]string{"User-Agent": "UA"})
	if err != nil || len(choices) != 1 {
		t.Fatal(choices)
	}
	got, h := choices[0].url, choices[0].headers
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
	mediaRelayWrap = func(ctx context.Context, raw string, headers map[string]string, _ bool) (string, error) {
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
	out, err := firstSpiderMedia(c, context.Background(), plan, s, spiderEpisode{flag: "line", id: "item-1"})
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
	_, err := firstSpiderMedia(c, context.Background(), plan, plan.Sources[0], spiderEpisode{flag: "line", id: "item-1"})
	if !errors.Is(err, spiderIssue("play")) {
		t.Fatal(err)
	}
}
func TestNestedSpiderMedia(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	site := scanSite("a", "a")
	plan := &cmsPlan{Version: 2, Sources: []cmsSite{site}}
	c.direct.plan = plan
	c.direct.expires = time.Now().Add(time.Minute)
	orig := jsonParseGet
	defer func() { jsonParseGet = orig }()
	jsonParseGet = func(context.Context, string, map[string]string) ([]byte, error) {
		t.Fatal("unexpected parser")
		return nil, nil
	}
	for _, tc := range []struct{ body, want string }{
		{`{"data":{"url":["https://cdn.example/a.mp4"],"parse":false}}`, "https://cdn.example/a.mp4"},
		{`{"url":"https://cdn.example/b.mp4","data":{"url":"https://cdn.example/a.mp4"}}`, "https://cdn.example/b.mp4"},
		{`{"url":"","data":{"url":"https://cdn.example/a.mp4"}}`, ""},
		{`{"parse":1,"data":{"parse":0,"url":"https://cdn.example/a.mp4"}}`, ""},
		{`{"parse":0,"data":{"jx":true,"playUrl":"json:https://parser.example/api","url":"https://cdn.example/a.mp4"}}`, ""},
		{`{"data":{"url":"https://127.0.0.1/a.mp4"}}`, ""},
	} {
		c.direct.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) { return tc.body, nil }
		got, err := firstSpiderMedia(c, t.Context(), plan, site, spiderEpisode{flag: "line", id: "item"})
		if got != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%s: %q %v", tc.body, got, err)
		}
	}
}

func TestParserQualityAndHeaders(t *testing.T) {
	orig := jsonParseGet
	defer func() { jsonParseGet = orig }()
	body := `{"headers":{"Referer":"outer","Origin":"origin","Cookie":"secret"},"data":{"url":["HD","https://cdn.example/hd.mp4","SD","https://cdn.example/sd.mp4"],"header":{"referer":"inner","Accept":"bad\r\nx"}}}`
	jsonParseGet = func(context.Context, string, map[string]string) ([]byte, error) { return []byte(body), nil }
	parse := func() []mediaChoice {
		result, err := (&apiClient{}).jsonParseEpisode(t.Context(), "https://page.example/1", "line", "", []boxParse{{Type: 1, URL: "https://parser.example/api"}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	choices := parse()
	if len(choices) != 2 || choices[1].url != "https://cdn.example/sd.mp4" {
		t.Fatal(choices)
	}
	got, h := choices[0].url, choices[0].headers
	if got != "https://cdn.example/hd.mp4" || len(h) != 2 || h["Referer"] != "inner" || h["Origin"] != "origin" {
		t.Fatal(got, h)
	}
	body = `{"data":{"url":"https://cdn.example/hd.mp4","jx":1}}`
	if got := parse(); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestSingleSpiderDetail(t *testing.T) {
	const video = `"vod_id":7,"vod_name":"Movie","vod_play_url":"HD$episode"`
	for _, body := range []string{"{" + video + "}", `{"data":{` + video + "}}"} {
		list, err := singleSpiderDetail([]byte(body), "7")
		if err != nil || len(list) != 1 || list[0].Play != "HD$episode" {
			t.Fatal(list, err)
		}
		if _, err := singleSpiderDetail([]byte(body), "8"); err == nil {
			t.Fatal("mismatched id")
		}
	}
	for _, body := range []string{`{"list":[],` + video + "}", `{"data":{"list":null,` + video + "}}"} {
		if _, err := singleSpiderDetail([]byte(body), "7"); err == nil {
			t.Fatal(body)
		}
	}
}

func firstSpiderMedia(c *apiClient, ctx context.Context, p *cmsPlan, s cmsSite, ep spiderEpisode) (string, error) {
	choices, err := c.spiderChoices(ctx, p, s, ep)
	if err != nil {
		return "", err
	}
	item := searchResult{Episodes: []string{""}}
	err = c.chooseMedia(ctx, p, &item, 0, choices, nil)
	return item.Episodes[0], err
}

func TestPlaybackChoicesSkipBrokenEntries(t *testing.T) {
	const first = "https://media.example/a.mp4?sig=a%2Bb"
	const second = "https://media.example/b.m3u8"
	for _, list := range []string{
		`["unavailable","https://media.example/a.mp4?sig=a%2Bb","https://media.example/b.m3u8"]`,
		`["HD",null,"https://media.example/a.mp4?sig=a%2Bb","SD","https://media.example/b.m3u8"]`,
		`[1080,"https://media.example/a.mp4?sig=a%2Bb",false,{},["https://ignore.example/b.mp4"],"https://media.example/b.m3u8"]`,
		`["https://media.example/a.mp4?sig=a%2Bb","bad1","bad2","bad3","bad4","bad5","bad6","bad7","https://media.example/b.m3u8"]`,
		`["https://media.example/a.mp4?sig=a%2Bb","https://127.0.0.1/1","https://127.0.0.1/2","https://127.0.0.1/3","https://127.0.0.1/4","https://127.0.0.1/5","https://127.0.0.1/6","https://127.0.0.1/7","https://media.example/b.m3u8"]`,
	} {
		reply, ok := decodePlayback([]byte(`{"data":{"url":` + list + `}}`))
		choices := reply.directChoices(nil, false)
		if !ok || len(choices) != 2 || choices[0].url != first || choices[1].url != second {
			t.Errorf("lost usable alternatives for %s: %v", list, choices)
		}
	}
}

func TestPlaybackChoicesDriveFlood(t *testing.T) {
	var links []string
	for _, id := range "abcdefghij" {
		links = append(links, "https://pan.quark.cn/s/"+string(id))
	}
	decode := func(links []string) playbackReply {
		reply, ok := decodePlayback([]byte(`{"url":["` + strings.Join(links, `","`) + `"]}`))
		if !ok {
			t.Fatal("empty reply")
		}
		return reply
	}
	share, ok := decode(links).shareError().(driveShare)
	if !ok || share.link != links[0] {
		t.Fatal("lost original drive fallback")
	}
	const media = "https://cdn.example/good.mp4?sig=x%2By"
	reply := decode(append(links, media))
	if choices := reply.directChoices(nil, false); len(choices) != 1 || choices[0].url != media {
		t.Fatal("drive pages displaced the playable file", choices)
	}
}

func TestPlaybackChoicesMalformedRecovery(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	site := scanSite("a", "a")
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	calls := 0
	c.direct.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		calls++
		return `{"url":["HD",null,1080,"https://cdn.example/first.mp4","https://cdn.example/first.mp4#dup",{},"https://cdn.example/next.mp4?sig=a%2Bb"]}`, nil
	}
	item := searchResult{Source: site.Key, Episodes: []string{""}, spiderEpisodes: []spiderEpisode{{"line", "1", site.cacheIdentity()}}}
	if err := c.resolvePhoneSpider(t.Context(), &item, 0); err != nil || item.Episodes[0] != "https://cdn.example/first.mp4" {
		t.Fatal(err, item.Episodes)
	}
	failed := map[string]bool{androidMediaKey(item.Episodes[0]): true}
	err := c.resolveSpiderRoutes(t.Context(), &item, 0, item.spiderNext, failed)
	if err != nil || calls != 1 || item.Episodes[0] != "https://cdn.example/next.mp4?sig=a%2Bb" || item.spiderQuality.available(0) {
		t.Fatal(err, calls, item.Episodes)
	}
}

func TestPlaybackChoicesParserArray(t *testing.T) {
	original := jsonParseGet
	defer func() { jsonParseGet = original }()
	calls := 0
	jsonParseGet = func(_ context.Context, endpoint string, _ map[string]string) ([]byte, error) {
		calls++
		if endpoint != "https://parser.example/api?url=episode-123" {
			t.Errorf("unexpected parser input: %s", endpoint)
		}
		return []byte(`{"data":{"url":[720,false,"https://127.0.0.1/a.mp4",null,"https://cdn.example/file?sig=a%2Bb@Referer=https://origin.example/"]}}`), nil
	}
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	site := scanSite("a", "a")
	site.Parses = []boxParse{{Type: 1, URL: "https://parser.example/api"}}
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	body := `{"parse":1,"url":["HD","episode-123"]}`
	c.direct.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		return body, nil
	}
	get := func() ([]mediaChoice, error) {
		return c.spiderChoices(t.Context(), p, site, spiderEpisode{flag: "line", id: "id"})
	}
	choices, err := get()
	if err != nil || len(choices) != 1 || choices[0].url != "https://cdn.example/file?sig=a%2Bb" || choices[0].headers["Referer"] != "https://origin.example/" {
		t.Fatal(choices, err)
	}
	for _, bad := range []string{`["HD","https://127.0.0.1/a.mp4"]`, `["HD","https://user@cdn.example/file"]`, `[{},"SD"]`, `[null,"HD"]`} {
		body = `{"parse":1,"url":` + bad + `}`
		if choices, _ := get(); len(choices) != 0 || calls != 1 {
			t.Fatal("invalid parser fallback", bad, calls)
		}
	}
}

func TestPlaybackChoicesBounded(t *testing.T) {
	const file = "https://cdn.example/only.mp4"
	padded := `[` + strings.Repeat("null,", 60000) + `"` + file + `"]`
	if got := playbackURLs([]byte(padded)); len(got) != 1 || got[0] != file {
		t.Fatal("large sparse list lost its only candidate", got)
	}
	if _, ok := decodePlayback([]byte(`{"url":["` + file + `",`)); ok {
		t.Error("accepted truncated playback reply")
	}
	reply, ok := decodePlayback([]byte(`{"url":["HD","https://cdn.example/a.mp4?sig=1@Referer=https://hd.example/","SD","https://cdn.example/a.mp4?sig=2","low","https://cdn.example/a.mp4?sig=2#other"]}`))
	if !ok {
		t.Fatal("missing choices")
	}
	choices := reply.directChoices(nil, false)
	if len(choices) != 2 || choices[0].headers["Referer"] != "https://hd.example/" || len(choices[1].headers) != 0 || choices[1].url != "https://cdn.example/a.mp4?sig=2" {
		t.Fatal(choices)
	}
	var urls []string
	for _, v := range "abcdefghijklmnopqrstuvwxyz01234567" {
		urls = append(urls, "https://cdn.example/"+string(v)+".mp4")
	}
	if got := playbackURLs([]byte(`["` + strings.Join(urls, `","`) + `"]`)); strings.Join(got, "|") != strings.Join(urls, "|") {
		t.Fatal(got)
	}
}

func TestPlaybackChoicesExpire(t *testing.T) {
	for _, mode := range []string{"plan", "network", "episode"} {
		t.Run(mode, func(t *testing.T) {
			c := newAPIClient("https://site.example", "tok")
			c.direct = newDirectCatalog()
			site := scanSite("a", "a")
			plan := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
			c.direct.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
				return `{"url":["https://cdn.example/a.mp4","https://cdn.example/b.mp4"]}`, nil
			}
			item := searchResult{Source: site.Key, Episodes: []string{"", ""}, spiderEpisodes: []spiderEpisode{{"line", "1", site.cacheIdentity()}, {"line", "2", site.cacheIdentity()}}}
			if err := c.resolvePhoneSpider(t.Context(), &item, 0); err != nil || !item.spiderQuality.available(0) {
				t.Fatal(err)
			}
			index := 0
			switch mode {
			case "plan":
				copyPlan := *plan
				c.direct.plan = &copyPlan
			case "network":
				c.direct.networkEpoch++
			case "episode":
				index = 1
			}
			if err := c.resolveSpiderRoutes(t.Context(), &item, index, item.spiderNext, nil); err == nil || item.Episodes[0] != "https://cdn.example/a.mp4" || item.Episodes[1] != "" {
				t.Fatal(err, item.Episodes)
			}
		})
	}
}
