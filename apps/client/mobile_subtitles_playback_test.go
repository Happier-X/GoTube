package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestPlaybackSubtitleLookup(t *testing.T) {
	d := &searchResult{Title: "星河", Year: "2024", Episodes: []string{"a", "b"}, EpisodeTitles: []string{"S02E09", "S02E08"}}
	q := playbackSubtitleQuery(d, 0)
	if !q.IsTV || q.Season != 2 || q.Episode != 9 || q.Year != "2024" {
		t.Fatal(q)
	}
	d.EpisodeTitles[1] = d.EpisodeTitles[0]
	if playbackSubtitleQuery(d, 0).Episode != 0 {
		t.Fatal("ambiguous episode")
	}
	for _, raw := range []string{"https://site.example/movie", "C:\\private\\file.mkv", "/storage/movie"} {
		if _, ok := subtitleQuery(q, raw, "2", "9"); ok {
			t.Fatal(raw)
		}
	}
	q.IsTV = false
	if edited, ok := subtitleQuery(q, "Movie", "", ""); !ok || edited.Episode != 0 || edited.Season != 0 || edited.Year != "" {
		t.Fatal(edited)
	}
}

func TestLibrarySubtitleUI(t *testing.T) {
	a := &app{}
	chrome := libraryChrome("private.mkv")
	chrome.subtitles.Set(parseSubtitles("00:00:01,000 --> 00:00:03,000\n字幕"))
	chrome.subtitleDelay.Set(500)
	tt := newTestUI(t, func() { ui.Column().Children(func() { a.libraryTracks(chrome, nil) }) }, 390, 1100)
	defer tt.Close()
	for _, label := range []string{"在线字幕", "确认搜索", "按季集搜索", "取消", "转换字幕"} {
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err, tt.Texts())
		}
		tt.Advance(time.Second)
		if label == "确认搜索" && !tt.HasText("请检查片名和季集编号") {
			t.Fatal(tt.Texts())
		}
	}
	if !tt.HasText("复制 VTT") || !tt.HasText("复制 SRT") || !tt.HasText("复制 TXT") || tt.Click("关闭字幕") != nil || chrome.subtitleDelay.Peek() != 0 || len(chrome.subtitles.Peek()) != 0 {
		t.Fatal(tt.Texts())
	}
}

func TestSubtitleDownloadRedirect(t *testing.T) {
	for _, raw := range []string{"http://subf2m.co/file", "https://127.0.0.1/file", "https://user@cdn.example/file", "https://cdn.example/file"} {
		req, err := http.NewRequest(http.MethodGet, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Referer", "https://subf2m.co/download")
		allowed := subtitleDownloadRedirect(req, []*http.Request{req}) == nil
		if allowed != (raw == "https://cdn.example/file") || allowed && req.Referer() != "" || subtitleDownloadRedirect(req, make([]*http.Request, 4)) == nil {
			t.Fatal(raw)
		}
	}
}

func TestOnlineSubtitlePlayback(t *testing.T) {
	client := &http.Client{Transport: subLookupTransport{updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Path {
		case "/subtitles/searchbytitle":
			body = `<a href="/subtitles/test">Test (2024)</a>`
		case "/subtitles/test/chinese-bg-code":
			body = `<li class="item"><a href="/subtitles/test/chinese-bg-code/12"></a></li>`
		case "/subtitles/test/english":
		case "/subtitles/test/chinese-bg-code/12/download":
			body = "[Events]\nDialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,{\\b1}字幕\\NTest"
		default:
			t.Error(r.URL)
		}
		resp := updateResponse(200, body)
		resp.Request = r
		return resp, nil
	})}}
	found, err := tvbox.ManagedSubtitles(t.Context(), client, tvbox.OnlineSubQuery{Title: "Test", Year: "2024", TMDBID: "12"})
	tracks := subtitleTracks(found)
	if err != nil || len(tracks) != 1 {
		t.Fatal(found, err)
	}
	rows := readTVSubtitles(t.Context(), client, tracks[0])
	if len(rows) != 1 || !rows[0].style.bold || subtitleAt(rows, 1500) != "字幕\nTest" || subtitleAt(rows, 3000) != "" {
		t.Fatal(rows)
	}
	for _, format := range []string{"SRT", "VTT"} {
		data := formatPlaybackSubtitles(rows, -1500, format)
		if !strings.Contains(data, "字幕\nTest") || subtitleAt(parseSubtitles(data), 0) != "字幕\nTest" || subtitleAt(parseSubtitles(data), 1500) != "" {
			t.Fatal(data)
		}
	}
}
