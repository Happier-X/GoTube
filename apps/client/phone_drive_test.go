package main

import (
	"context"
	"strings"
	"testing"
)

func TestDriveHosts(t *testing.T) {
	for host, name := range map[string]string{"pan.quark.cn": "夸克网盘", "drive.uc.cn": "UC 网盘", "www.alipan.com": "阿里云盘", "www.aliyundrive.com": "阿里云盘"} {
		base := "https://" + host + "/s/SecretID"
		s, ok := parseDriveShare(base + "?pwd=abcd&redirect=https://other.example#private")
		if !ok || s.link != base+"?pwd=abcd" || s.provider != name || strings.Contains(s.Error(), "SecretID") || strings.Contains(s.Error(), "abcd") {
			t.Fatal(host)
		}
	}
	for _, bad := range []string{"http://pan.quark.cn/s/demo", "https://pan.quark.cn.example.com/s/demo", "https://user@drive.uc.cn/s/id", "https://drive.uc.cn:8000/s/id", "https://alipan.com/s/%2E%2E", "https://www.alipan.com/s/a.mp4", "https://pan.quark.cn/login"} {
		if _, ok := parseDriveShare(bad); ok {
			t.Fatal(bad)
		}
	}
}

func TestDriveDirectEpisode(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	item := searchResult{Source: "demo", ID: "1", Title: "剧", Episodes: []string{"https://drive.uc.cn/s/PrivateID"}}
	result := c.resolvePlayback(t.Context(), item, item, 0, false, false, &watchDetail{detail: item})
	if result.share.provider != "UC 网盘" || result.media != "" || strings.Contains(result.problem, "PrivateID") {
		t.Fatal(result.problem)
	}
}

func TestDriveAutoFallback(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	site := scanSite("a", "a")
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	var backup bool
	c.direct.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" {
			return `{"vod_id":"1","vod_name":"剧","vod_play_from":"a$$$b","vod_play_url":"1$a1$$$1$b1"}`, nil
		}
		if value == "a1" {
			return `{"data":{"url":"https://pan.quark.cn/s/SecretID?pwd=abcd"}}`, nil
		}
		if backup {
			return `{"url":"https://media.example/ok.mp4"}`, nil
		}
		return `{"parse":1}`, nil
	}
	list, err := c.direct.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	item := list[0]
	err = c.resolvePhoneSpider(t.Context(), &item, 0)
	if s, ok := err.(driveShare); !ok || s.provider != "夸克网盘" {
		t.Fatal(err)
	}
	backup = true
	if err := c.resolvePhoneSpider(t.Context(), &item, 0); err != nil || item.Episodes[0] != "https://media.example/ok.mp4" {
		t.Fatal(err)
	}
}

func TestDriveFileFallback(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	site := scanSite("a", "a")
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	var calls []string
	c.direct.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" {
			return `{"vod_id":"1","vod_name":"剧","vod_play_from":"a$$$b$$$c","vod_play_url":"EP01$a1#EP02$a2#EP03$a3$$$EP02 上.mp4$half#EP02 ~ EP03.mkv$range$$$第２集.mkv$b2#第１集.mp4$b1"}`, nil
		}
		calls = append(calls, value)
		if value == "a2" {
			return `{"url":"https://pan.quark.cn/s/demo"}`, nil
		}
		if value != "b2" || flag != "c" {
			t.Errorf("wrong backup token %q on line %q", value, flag)
		}
		return `{"url":"https://media.example/two.mp4?sig=a%2Bb"}`, nil
	}
	rows, err := c.direct.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	item := rows[0]
	if err := c.resolvePhoneSpider(t.Context(), &item, 1); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "a2,b2" || item.Episodes[1] != "https://media.example/two.mp4?sig=a%2Bb" {
		t.Fatal(calls, item.Episodes)
	}
}

func TestDriveSeasonFileFallback(t *testing.T) {
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	site := scanSite("a", "a")
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	var calls []string
	c.direct.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" {
			return `{"vod_id":"1","vod_name":"剧","vod_play_from":"main$$$drive","vod_play_url":"S02E01$a1#S02E02$a2#S02E03$a3#S02E04$a4$$$剧.S02E02.Part1.mkv$half#剧.2026.S01E02.1080p.mkv$old#剧.2026.S02E02.1080p.WEB-DL.mkv$right"}`, nil
		}
		calls = append(calls, flag+"/"+value)
		if value == "a2" {
			return `{"url":"https://pan.quark.cn/s/demo"}`, nil
		}
		return `{"url":"https://media.example/two.mp4?sig=a%2Bb"}`, nil
	}
	rows, err := c.direct.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(rows) != 1 {
		t.Fatal(err)
	}
	item := rows[0]
	if err := c.resolvePhoneSpider(t.Context(), &item, 1); err != nil {
		t.Fatal(err)
	}
	if strings.Join(calls, ",") != "main/a2,drive/right" || item.Episodes[1] != "https://media.example/two.mp4?sig=a%2Bb" {
		t.Fatal(calls, item.Episodes)
	}
}

func TestDriveParser(t *testing.T) {
	orig := jsonParseGet
	defer func() { jsonParseGet = orig }()
	body := `{"data":{"url":"https://www.alipan.com/s/SecretID"}}`
	jsonParseGet = func(context.Context, string, map[string]string) ([]byte, error) { return []byte(body), nil }
	parse := func() ([]mediaChoice, error) {
		return (&apiClient{}).jsonParseEpisode(t.Context(), "https://page.example/watch", "a", "", []boxParse{{Type: 1, URL: "https://parse.example/api"}}, nil)
	}
	choices, err := parse()
	if _, ok := err.(driveShare); !ok || len(choices) > 0 {
		t.Fatal(err)
	}
	body = `{"url":["https://www.alipan.com/s/SecretID","https://media.example/ok.mp4"]}`
	choices, err = parse()
	if err != nil || len(choices) != 1 || choices[0].url != "https://media.example/ok.mp4" {
		t.Fatal(err)
	}
}

func TestDrivePickerSelection(t *testing.T) {
	const raw = "content://com.android.providers.media.documents/document/video%3A17"
	v := videoSelection{Selected: 6, Files: []pickedVideo{
		{raw, "电影\n\u202e.mp4"}, {raw, "重复"}, {"file:///secret", "文件"}, {"https://example.org/a", "远程"}, {"content://user@host/doc", "错误"}, {"content://drive.example/f/2", ""},
	}}
	files, msg := v.videos()
	if len(files) != 2 || files[0].Name != "电影.mp4" || files[0].URI != raw || files[1].Name != "视频 2" || msg == "" {
		t.Fatal(files, msg)
	}
	if mediaURLProblem(raw, "https://site.example") == "" {
		t.Fatal("content URI accepted as network media")
	}
	if got, msg := (videoSelection{}).videos(); len(got) != 0 || msg != "" {
		t.Fatal("cancel should be silent")
	}
	v.Selected = 51
	if got, msg := v.videos(); len(got) != 0 || msg == "" {
		t.Fatal("oversized selection")
	}
}
