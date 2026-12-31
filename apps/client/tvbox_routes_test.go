package main

import (
	"context"
	"testing"
)

func TestMyTVDirectRoutes(t *testing.T) {
	v := cmsVideo{ID: "1", Title: "剧", From: "web$$$file$$$HLS-m3u8$$$预告", Play: "1$https://web.example/watch/1$$$1$https://cdn.example/movie.mp4$$$1$https://cdn.example/play.m3u8?sig=a%2Bb$$$1$https://cdn.example/ad.mp4"}
	site := scanSite("a", "a")
	item := v.result(site)
	if item.Episodes[0] != "https://cdn.example/play.m3u8?sig=a%2Bb" || len(item.cmsBackup[0]) != 2 {
		t.Fatal(item.Episodes, item.cmsBackup)
	}
	d := newDirectCatalog()
	p := &cmsPlan{Version: 1, Sources: []cmsSite{site}}
	d.plan = p
	d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		return `{"vod_id":"1","vod_name":"剧","vod_play_from":"web$$$file$$$HLS-m3u8","vod_play_url":"1$opaque$$$1$https://cdn.example/movie.mp4$$$1$https://cdn.example/play.m3u8?sig=a%2Bb"}`, nil
	}
	list, err := d.spiderList(t.Context(), site, p, "ids", "1")
	if len(list) != 1 || list[0].spiderDetailID != "1" {
		t.Fatal("missing original JAR detail ID", err)
	}
	if err != nil || len(list) != 1 || list[0].spiderEpisodes[0].flag != "HLS-m3u8" || list[0].Episodes[0] != "tvbox-local:0" {
		t.Fatal(err, list)
	}
	v.Play = "1$https://web.example/watch/1#2$https://web.example/watch/2$$$1$https://cdn.example/movie.mp4"
	if len(v.result(site).Episodes) != 2 {
		t.Fatal("direct priority hid episodes")
	}
}

func TestMyTVObjectStreams(t *testing.T) {
	body := []byte("\ufeff" + `{"data":{"vod_id":"1","vod_name":"剧","vod_play_url":"1$abc"}}`)
	if _, err := singleSpiderDetail(body, "1"); err != nil {
		t.Fatal(err)
	}
	if _, err := singleSpiderDetail(body, "2"); err == nil {
		t.Fatal("accepted mismatched plugin detail")
	}
	reply, ok := decodePlayback([]byte("\ufeff" + `{"header":{"User-Agent":"Demo"},"url":[
 {"url":"https://127.0.0.1/bad.mp4"},{"url":false},{"url":["bad"]},
 {"name":"HD","url":"https://cdn.example/movie.mp4?sig=a%2Bb"},
 "duplicate","https://cdn.example/movie.mp4?sig=a%2Bb#dup",
 "SD","https://cdn.example/another.mp4"]}`))
	choices := reply.directChoices(nil, false)
	if !ok || len(choices) != 2 || choices[0].url != "https://cdn.example/movie.mp4?sig=a%2Bb" || choices[1].url != "https://cdn.example/another.mp4" || choices[0].headers["User-Agent"] != "Demo" {
		t.Fatal(choices)
	}
}

func TestMyTVParserPrefix(t *testing.T) {
	const input = "https://cdn.example/x?sig=a%2Bb&n=1"
	const escaped = "https%3A%2F%2Fcdn.example%2Fx%3Fsig%3Da%252Bb%26n%3D1"
	const base = "https://parser.example/play"
	for suffix, want := range map[string]string{
		"": "?url=" + escaped, "?url=": "?url=" + escaped, "?token=a%2Bb&v=": "?token=a%2Bb&v=" + escaped,
		"?x=1": "?x=1&url=" + escaped, "?x=1&": "?x=1&url=" + escaped, "?v={url}&x=1": "?v=" + escaped + "&x=1",
	} {
		if got := parserRequestURL(base+suffix, input); got != base+want {
			t.Errorf("%s: %s", suffix, got)
		}
	}
}
