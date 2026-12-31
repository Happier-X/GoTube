package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODMetadata(t *testing.T) {
	d := watchFilm()
	d.hit.item.Title = "星河 第二季 (2024)"
	c := newAPIClient("https://site.example", "")
	failCredits := false
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.URL.Host != "site.example" || strings.Contains(r.URL.String(), "lists.example") {
			t.Error(r.URL)
		}
		var body string
		switch r.URL.Path {
		case "/api/tmdb/search":
			if len(q) != 1 || q.Get("query") != "星河" {
				t.Error(q)
			}
			body = `{"results":[{"media_type":"person","id":1},{"media_type":"movie","title":"星河","id":2,"release_date":"2024-08-01"},{"media_type":"tv","id":3,"name":"星河","first_air_date":"2022-01-01"}]}`
		case "/api/tmdb-details":
			if q.Get("cachedId") != "tv:3" {
				t.Error(q)
			}
			body = `{"tmdbId":"tv:3","title":"星河","genres":[{"name":"科幻"}],"poster":"https://img.example/p.jpg","backdrop":"https://img.example/b.jpg","rating":"8.5"}`
		case "/api/tmdb/credits":
			if q.Get("id") != "3" || q.Get("type") != "tv" {
				t.Error(q)
			}
			if failCredits {
				return nil, errors.New("unavailable")
			}
			body = `{"cast":[{"name":"甲","character":"小王"}],"crew":[{"name":"乙","job":"Director"},{"name":"丙","job":"Editor"}]}`
		case "/api/tmdb-recommendations":
			if q.Get("cachedId") != "tv:3" {
				t.Error(q)
			}
			body = `{"recommendations":[{"title":"星河","poster":"https://img.example/1"},{"title":"山海","poster":"https://img.example/2","rating":"9.1"},{"title":"山海","poster":"https://img.example/3"}]}`
		default:
			t.Error(r.URL)
		}
		resp := updateResponse(200, body)
		resp.Request = r
		return resp, nil
	})
	list, match, err := c.vodCandidates(t.Context(), d)
	if err != nil || len(list) != 2 || match == nil || match.ID != 3 {
		t.Fatal(list, match, err)
	}
	meta := c.vodMetadata(t.Context(), *match)
	if len(meta.missing) != 0 || meta.info.Rating != "8.5" || meta.info.Backdrop == "" || meta.info.Poster == "" || !slices.Equal(meta.cast, []string{"甲 饰 小王"}) || !slices.Equal(meta.directors, []string{"乙"}) || len(meta.related) != 1 || meta.related[0].Title != "山海" {
		t.Fatal(meta)
	}
	failCredits = true
	meta = c.vodMetadata(t.Context(), *match)
	if !slices.Equal(meta.missing, []string{"演职员"}) || meta.info.Title != "星河" || len(meta.related) != 1 {
		t.Fatal(meta)
	}
	d.hit.item.Title = "星河"
	d.hit.item.Year = "1990"
	if list, match, err = c.vodCandidates(t.Context(), d); err != nil || len(list) != 2 || match != nil {
		t.Fatal("year mismatch", list, match, err)
	}
	d.hit.item.Title = "https://lists.example/secret?key=private"
	if list, _, _ := c.vodCandidates(t.Context(), d); len(list) != 0 {
		t.Fatal("unsafe title sent")
	}
}

func TestVODFollowUpdates(t *testing.T) {
	d := watchFilm()
	key := phoneKey("主线")
	now := time.Now()
	row := vodFollow{Ref: d.bookmark(), Route: key, Known: d.followEpisodes(key), Checked: now}
	if len(row.Known) != 3 {
		t.Fatal(row)
	}
	line := &d.detail.Routes[0]
	slices.Reverse(line.Episodes)
	line.Episodes[0].URL = "https://cdn.example/rotated"
	d.detail.Routes[1].Episodes = append(d.detail.Routes[1].Episodes, tvbox.Episode{Name: "第4集"})
	line.Episodes = append(line.Episodes, tvbox.Episode{Name: "第01集"}, tvbox.Episode{Name: "第5集", GeneratedName: true})
	if result, ok := row.updated(d, now); !ok || result.New != 0 {
		t.Fatal("duplicate or secondary route", result)
	}
	line.Episodes = append(line.Episodes, tvbox.Episode{Name: "第4集"})
	result, ok := row.updated(d, now)
	if !ok || result.New != 1 || len(result.Known) != 4 {
		t.Fatal(result)
	}
	if again, ok := result.updated(d, now); !ok || again.New != 1 {
		t.Fatal("notified twice", again)
	}
	line.Episodes = []tvbox.Episode{{Name: "第15集"}}
	if _, ok := result.updated(d, now); ok {
		t.Fatal("unrelated list")
	}
	p := vodProfile{dir: t.TempDir()}
	_, err := p.follows(t.Context(), func(vodFollows) (vodFollows, error) { return vodFollows{result}, nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.follows(ctx, func(vodFollows) (vodFollows, error) { return nil, nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	saved, err := p.follows(t.Context(), nil)
	if err != nil || len(*saved) != 1 || (*saved)[0].New != 1 || !slices.Equal((*saved)[0].Known, result.Known) {
		t.Fatal(saved, err)
	}
	raw, err := os.ReadFile(p.dir + "/watch/following.json")
	if err != nil || strings.Contains(string(raw), "cdn.example") || strings.Contains(string(raw), "private") {
		t.Fatal(string(raw), err)
	}
}

func TestVODFollowReopen(t *testing.T) {
	ctx := t.Context()
	var onDetail func()
	episodes := "第1集$https://cdn.example/1.mp4"
	p := testVOD(t, func(r *http.Request) string {
		switch r.URL.Path {
		case "/root":
			return vodDoc
		case "/api.php/provide/vod":
			if onDetail != nil {
				onDetail()
			}
			return `{"list":[{"vod_id":"7","vod_name":"星河","vod_play_from":"主线","vod_play_url":"` + episodes + `"}]}`
		}
		t.Error(r.URL)
		return ""
	})
	sel, err := p.selectSub(ctx, tvbox.Subscription{Name: "剧集", URL: "https://lists.example/root"}, "")
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.film(ctx, vodHit{source: vodSource{sel: sel, page: vodPage{site: sel.cfg.Sites[0]}}, item: searchResult{ID: "7"}})
	if err != nil {
		t.Fatal(err)
	}
	st := tvbox.NewStore(p.dir).LoadState()
	key := phoneKey("主线")
	before, err := p.follows(ctx, func(vodFollows) (vodFollows, error) {
		return vodFollows{{Ref: d.bookmark(), Route: key, Known: d.followEpisodes(key), Checked: time.Now().Add(-2 * time.Hour)}}, nil
	})
	if err != nil || before.routeFor(d) != 0 {
		t.Fatal(err, before)
	}
	episodes += "#第2集$https://cdn.example/2.mp4"
	current, n, err := p.refreshFollows(ctx, ctx, st, *before)
	if err != nil || n != 1 || (*current)[0].New != 1 {
		t.Fatal(err, n, current)
	}
	saved, err := p.follows(ctx, nil)
	if err != nil || (*saved)[0].New != 1 {
		t.Fatal(err, saved)
	}
	onDetail = func() {
		_, e := p.follows(ctx, func(vodFollows) (vodFollows, error) { return nil, nil })
		if e != nil {
			t.Error(e)
		}
	}
	episodes += "#第3集$https://cdn.example/3.mp4"
	after, n, err := p.refreshFollows(ctx, ctx, st, *current)
	if err != nil || n != 0 || len(*after) != 0 {
		t.Fatal("restored removed follow", err, n, after)
	}
}

func TestVODSubscriptionBackup(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	st := tvbox.State{TMDBKey: "private", PanCookies: map[string]string{"a": "private"}, SearchHistory: []string{"private"}, ActiveSubID: "foreign", ActiveDepotURL: "https://lists.example/one\nhttps://lists.example/two", ActiveSiteKey: "selected", Subscriptions: []tvbox.Subscription{
		{URL: "https://lists.example/a", Name: "更新", ID: "foreign", UserAgent: "private"},
		{URL: "https://lists.example/new", Name: "新", ID: "existing"},
		{URL: "inline-abcdefabcdef.json", Name: "private"},
		{URL: "https://lists.example/secret?key=private"},
		{URL: "https://127.0.0.1/file"},
		{URL: "https://lists.example/a", Name: "重复"},
	}}
	b := portableVOD(st)
	if b.skipped != 4 || len(b.state.Subscriptions) != 2 {
		t.Fatal(b)
	}
	var output, path string
	_, err := b.export(ctx, dir, func(file, name string) (string, error) {
		path = file
		if name != tvbox.BackupName {
			t.Error(name)
		}
		raw, err := os.ReadFile(file)
		output = string(raw)
		return name, err
	})
	if err != nil || strings.Contains(output, "private") || strings.Contains(output, "foreign") || strings.Contains(output, "inline-") {
		t.Fatal(output, err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("export temp file left behind")
	}
	read, err := parseVODBackup("\uFEFF" + output)
	if err != nil {
		t.Fatal(err)
	}
	local := tvbox.State{ActiveSubID: "local", ActiveDepotURL: "https://old.example/a", ActiveSiteKey: "old", Subscriptions: []tvbox.Subscription{{ID: "existing", Name: "保留", URL: "https://lists.example/old"}, {ID: "local", Name: "之前", URL: "https://lists.example/a", UserAgent: "localUA"}}}
	merged := read.merge(local)
	if len(merged.Subscriptions) != 3 || merged.ActiveSubID != "local" || merged.ActiveDepotURL != st.ActiveDepotURL || merged.ActiveSiteKey != "selected" || merged.Subscriptions[1].Name != "更新" || merged.Subscriptions[1].UserAgent != "localUA" || merged.Subscriptions[2].ID == "existing" || local.Subscriptions[1].Name != "之前" {
		t.Fatal(merged)
	}
	if again := read.merge(merged); len(again.Subscriptions) != 3 {
		t.Fatal("duplicate merge")
	}
	for _, bad := range []string{`{}`, `{`, `{"subscriptions":[{"url":"https://localhost/config"}]}`, strings.Repeat(" ", tvbox.BackupMaxBytes+1)} {
		if _, err := parseVODBackup(bad); err == nil {
			t.Fatal("bad backup")
		}
	}
}

func TestVODDiscoveryUI(t *testing.T) {
	d := watchFilm()
	d.detail.Vod.Actor = "甲、乙"
	d.detail.Vod.Director = "丙"
	d.detail.Vod.Score = "9.0"
	rows := vodFollows{{Ref: d.bookmark(), New: 2, Checked: time.Now()}}
	m := vodManager{following: ui.NewSignal(&rows), checking: ui.NewSignal(false), followStatus: ui.NewSignal(""), watch: tvbox.NewStore(""), revision: ui.NewSignal(0), task: mobileTask{a: &app{}, busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	selected := ui.NewSignal(localVOD)
	var opened string
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			sourceTabs(selected, siteVOD, localVOD, vodFollowing)
			ui.Dynamic(func() {
				if kind := selected.Get(); kind == vodFollowing {
					m.watchRows(kind, ui.NewSignal(""), func(ref tvbox.FavoriteEntry, _ bool) { opened = ref.Title })
					return
				}
				m.filmInfo(d)
				m.backupPanel()
			})
		})
	}, 430, 920)
	defer tt.Close()
	if !tt.HasText("主演  甲、乙") || !tt.HasText("导演  丙") || tt.Click("订阅备份与恢复") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("导出订阅备份") || tt.Click(vodFollowing) != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if !tt.HasText("新增 2 集 · 标为已读") || tt.Click("星河") != nil || opened != "星河" {
		t.Fatal(tt.Texts(), opened)
	}
}
