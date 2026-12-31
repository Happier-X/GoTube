package main

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODLookupMetadata(t *testing.T) {
	d := watchFilm()
	d.hit.item.Year = "2024"
	c := vodCursor{d, 0, 1}
	eps := c.line().Episodes
	eps[1].Name = "S02E09"
	q := c.lookup()
	if q.Title != "星河" || q.Year != "2024" || !q.IsTV || q.Season != 2 || q.Episode != 9 || vodMatchName(q) != "星河 S02E09" {
		t.Fatal(q)
	}
	if edited, ok := subtitleQuery(q, "  银河 ", "3", "14"); !ok || edited.Title != "银河" || edited.Year != "" || edited.Season != 3 || edited.Episode != 14 {
		t.Fatal(edited, ok)
	}
	for _, bad := range []string{"0", "-3", "4a", "100000"} {
		if _, ok := subtitleQuery(q, q.Title, "2", bad); ok {
			t.Fatal(bad)
		}
	}
	eps[2].Name = eps[1].Name
	if got := vodMatchName(c.lookup()); got != "" {
		t.Fatal("ambiguous episode", got)
	}
	d.hit.item.Title = "https://cdn.example/film?sig=private"
	if c.lookup().Title != "" {
		t.Fatal("URL in query")
	}
	d = watchFilm()
	d.detail.Routes[0].Episodes = []tvbox.Episode{{Name: "正片"}}
	q = (vodCursor{d, 0, 0}).lookup()
	if q.IsTV || vodMatchName(q) != "星河" {
		t.Fatal(q)
	}
}

func TestVODDanmakuSources(t *testing.T) {
	calls := 0
	p := testVOD(t, func(r *http.Request) string {
		calls++
		if r.Header.Get("Referer") != "" || r.URL.Host != "dan.example" {
			t.Error(r.URL, r.Header)
		}
		switch r.URL.Path {
		case "/custom/api/v2/search/episodes":
			if r.URL.Query().Get("anime") != "星河" {
				t.Error(r.URL)
			}
			return `{"animes":[{"animeTitle":"星河","episodes":[{"episodeId":"ep-2","episodeTitle":"第二集"}]}]}`
		case "/custom/api/v2/comment/ep-2":
			if r.URL.Query().Get("withRelated") != "true" {
				t.Error(r.URL)
			}
			return `{"comments":[{"p":"5.4,1,12","m":"晚"},{"p":"2.2,1,12","m":"  重复  "},{"p":"90000,1,1","m":"忽略"}]}`
		case "/feed.xml":
			return `<i><d p="2.9,1,18,255">重复</d><d p="1,1,18,255">早</d></i>`
		}
		t.Error(r.URL)
		return ""
	})
	const source = "https://dan.example/custom"
	store := tvbox.NewStore(p.dir)
	if _, err := store.SetDanmakuSource(source); err != nil {
		t.Fatal(err)
	}
	if tvbox.NewStore(p.dir).LoadState().DanmakuSource != source {
		t.Fatal("missing source")
	}
	matches, err := tvbox.NewLibraryReader(p.http).SearchDanmaku(t.Context(), source, "星河")
	if err != nil || len(matches) != 1 {
		t.Fatal(matches, err)
	}
	custom, err := p.loadComments(t.Context(), source, matches[0].ID)
	if err != nil || len(custom.items) != 2 {
		t.Fatal(custom, err)
	}
	feed, err := p.loadComments(t.Context(), "https://dan.example/feed.xml", "")
	if err != nil || len(feed.items) != 2 {
		t.Fatal(feed, err)
	}
	for _, raw := range []string{"http://dan.example/feed", "https://127.0.0.1/a", "https://user:pass@dan.example/a", "file:///feed"} {
		if _, err := p.loadComments(t.Context(), raw, ""); err == nil {
			t.Fatal(raw)
		}
	}
	if calls != 3 {
		t.Fatal(calls)
	}
	var chrome androidPlayback
	d := newVODComments(&chrome, settings{})
	d.set(vodFeedComments, "片源", feed)
	d.set(vodCustomComments, "自定义", custom)
	d.set(vodSiteComments, "站点", commentBatch{items: []timedComment{{3, "中"}, {5, "晚"}}, rules: []commentRule{{Enabled: true, Keyword: "重复"}}})
	if !slices.Equal(chrome.comments.Peek(), []timedComment{{1, "早"}, {3, "中"}, {5, "晚"}}) || len(d.track.raw.Peek()) != 4 {
		t.Fatal(chrome.comments.Peek(), d.track.raw.Peek())
	}
	d.set(vodCustomComments, "", commentBatch{})
	d.set(vodSiteComments, "", commentBatch{})
	if !slices.Equal(chrome.comments.Peek(), feed.items) {
		t.Fatal(chrome.comments.Peek())
	}
}
func TestVODParserDanmaku(t *testing.T) {
	p := testVOD(t, func(r *http.Request) string {
		if r.URL.Host == "t4.example" {
			return `{"url":"https://page.example/watch","jx":1,"danmaku":[{"url":"https://dan.example/episode.xml"}],"subs":[{"name":"简中","url":"https://cdn.example/zh.srt"}]}`
		}
		if r.URL.Host == "parser.example" {
			return `{"data":{"url":"https://cdn.example/v.mp4"}}`
		}
		t.Fatal(r.URL)
		return ""
	})
	sel := openVODFixture(t, p, `{"sites":[{"key":"t4","name":"四","type":4,"api":"https://t4.example/api"}],"parses":[{"type":1,"url":"https://parser.example/p?url="}]}`)
	v, err := p.resolveEpisode(t.Context(), sel.cfg, vodPage{site: sel.cfg.Sites[0]}, "7", "line", tvbox.Episode{URL: "id"}, "https://site.example")
	if err != nil || v.danmaku != "https://dan.example/episode.xml" || len(v.tracks) != 1 {
		t.Fatal(v, err)
	}
	r, ok := decodePlayback([]byte(`{"url":"https://cdn.example/v.mp4","danmaku":"http://localhost/private"}`))
	if !ok || r.danmaku != "" {
		t.Fatal(r)
	}
}
func TestVODCommentsAndSubtitleUI(t *testing.T) {
	a := &app{api: &apiClient{base: "https://site.example"}}
	m := vodManager{task: mobileTask{a: a, busy: ui.NewSignal(false), status: ui.NewSignal("")}, watch: tvbox.NewStore("")}
	_, _ = m.watch.SetDanmakuSource("https://dan.example/api/v2")
	chrome := libraryChrome("第2集")
	d := newVODComments(&chrome, settings{})
	q := (vodCursor{watchFilm(), 0, 1}).lookup()
	chrome.subtitles.Set(parseSubtitles("00:00:01,000 --> 00:00:03,000\n字幕"))
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			m.commentTools(d, q, "https://dan.example/feed.xml")
			a.subtitleTools(chrome.subtitles, chrome.subtitleDelay, nil, []tvSubtitle{{"简中", "https://cdn.example/a.srt"}}, q)
		})
	}, 540, 1800)
	defer tt.Close()
	if tt.Click("弹幕匹配与聚合") != nil || tt.Click("在线字幕") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	for _, label := range []string{"搜索弹幕", "匹配站点弹幕", "加载弹幕直链", "加载片源弹幕", "弹幕设置", "确认搜索", "片源字幕 · 简中"} {
		if !tt.HasText(label) {
			t.Fatal(label, tt.Texts())
		}
	}
	if tt.Click("提前 0.1 秒") != nil || chrome.subtitleDelay.Peek() != -100 || tt.Click("延后") != nil || chrome.subtitleDelay.Peek() != 400 || tt.Click("复位") != nil || chrome.subtitleDelay.Peek() != 0 {
		t.Fatal(tt.Texts())
	}
	d.set(vodFeedComments, "片源弹幕", commentBatch{items: []timedComment{{1, "消息"}}})
	tt.Advance(time.Second)
	if tt.Click("关闭弹幕") != nil || !d.hidden.Peek() || len(chrome.comments.Peek()) != 1 {
		t.Fatal(tt.Texts())
	}
	if tt.Click("清除弹幕") != nil || len(chrome.comments.Peek()) != 0 {
		t.Fatal(tt.Texts())
	}
}
func TestVODCastSelection(t *testing.T) {
	const base = "https://site.example"
	a := &app{api: &apiClient{base: base}}
	c := newVODCast()
	c.target.Set(tvbox.CastDevice{Name: "TV", ControlURL: "http://192.168.1.20/av"})
	c.sent = "https://cdn.example/1.mp4"
	const next = "https://cdn.example/2.mp4"
	if c.shouldSend(next, base) {
		t.Fatal("follow without opt-in")
	}
	c.follow.Set(true)
	if !c.shouldSend(next, base) || c.shouldSend(c.sent, base) {
		t.Fatal("follow identity")
	}
	for _, raw := range []string{"", base + "/api/video", "http://127.0.0.1:12345/relay", "https://192.168.0.1/private"} {
		if c.shouldSend(raw, base) {
			t.Fatal(raw)
		}
	}
	media := ui.NewSignal("")
	tt := newTestUI(t, func() { ui.Column().Children(func() { a.castPanel(media, "星河 · 第2集", c.target, c, nil) }) }, 430, 1100)
	defer tt.Close()
	tt.Advance(time.Second)
	if tt.Click("投送当前集") != nil || !strings.Contains(strings.Join(tt.Texts(), " "), "无法直连") || !tt.HasText("暂停电视") || !tt.HasText("停止投屏") {
		t.Fatal(tt.Texts())
	}
}
