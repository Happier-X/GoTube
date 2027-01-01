package lounge

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestTVMediaHeaders(t *testing.T) {
	rows := directStreams([]byte(`{"header":"{\"user-agent\":\"TV/1\"}","data":{"headers":{"referer":"https://watch.example/"},"url":[
        "HD","https://cdn.example/hd.mp4@User-Agent=TV/2",
        {"url":"https://cdn.example/low.mp4","header":{"Referer":"https://other.example/movie"}},
        {"url":"https://cdn.example/bad.mp4","headers":{"Authorization":"private"}},
        "SD","https://cdn.example/sd.mp4"]}}`))
	if len(rows) != 3 || rows[0].URL != "https://cdn.example/hd.mp4" || rows[0].Headers["User-Agent"] != "TV/2" ||
		rows[1].Headers["Referer"] != "https://other.example/movie" || rows[1].Headers["User-Agent"] != "TV/1" ||
		rows[2].Headers["Referer"] != "https://watch.example/" || rows[2].Headers["User-Agent"] != "TV/1" {
		t.Fatal(rows)
	}
	for _, payload := range []string{
		`{"header":{"User-Agent":"bad\r\nCookie: private"}}`, `{"header":{"User-Agent":true}}`,
		`{"header":{"Referer":"http://watch.example/"}}`, `{"header":{"Referer":"https://user:private@watch.example/"}}`,
		`{"header":{"Referer":"https://watch.example/?token=private"}}`, `{"header":{"Referer":"https://192.168.1.2/"}}`,
		`{"header":{"User-Agent":"TV","cOoKiE":"private"}}`, `{"header":{"Proxy-Authorization":"private"}}`,
		`{"headers":{"Host":"localhost"}}`, `{"headers":"invalid"}`, `{"headers":{"User-Agent":"` + strings.Repeat("x", 1025) + `"}}`,
	} {
		b := []byte(payload[:len(payload)-1] + `,"data":{"url":"https://cdn.example/v.mp4"}}`)
		if got := directStreams(b); len(got) != 0 {
			t.Errorf("accepted %s", payload)
		}
	}
	for _, suffix := range []string{"@Cookie=private", "@Authorization=private", "@Referer=https://tv.local/", "@User-Agent=TV@Cookie=x", "|Cookie=x"} {
		if _, ok := directStream("https://cdn.example/movie.mp4"+suffix, "", nil); ok {
			t.Error(suffix)
		}
	}
}

func TestTVWrappedDirectStream(t *testing.T) {
	const wrapper = "http://127.0.0.1:10078/dovi/stream.mkv?u="
	v, ok := directStream(wrapper+"https%3A%2F%2Fcdn.example%2Fa%20b.mp4", "HD", nil)
	if !ok || v.URL != "https://cdn.example/a%20b.mp4" {
		t.Fatal(v)
	}
	v, ok = directStream(`https://cdn.example/a.mp4@Headers={"User-Agent":"TV/1"}`, "", nil)
	if !ok || v.Headers["User-Agent"] != "TV/1" {
		t.Fatal(v)
	}
	for _, raw := range []string{wrapper + "https://192.168.1.1/x.mp4", wrapper + "http://cdn.example/x.mp4", `https://cdn.example/x.mp4@Headers={"Cookie":"private"}`} {
		if _, ok := directStream(raw, "", nil); ok {
			t.Error(raw)
		}
	}
}

func TestTVPlayHeadersAreEphemeral(t *testing.T) {
	cat := fixtureCatalog(t)
	cat.Sources[0].Site.Headers = map[string]string{"user-agent": "TV/1", "Referer": "https://watch.example/", "Cookie": "private", "Authorization": "private"}
	srv, post := startTest(t, t.TempDir(), cat)
	token := pairToken(t, post("pair", "", request{Name: "TV", Code: srv.NewCode()}, 200))
	query := request{Site: "a", ID: "42", Keyword: "film"}
	post("search", token, query, 200)
	var detail struct{ Episodes []episode }
	if err := json.Unmarshal(post("detail", token, query, 200), &detail); err != nil || len(detail.Episodes) != 1 {
		t.Fatal(err)
	}
	ep := detail.Episodes[0]
	play := request{Site: "a", ID: ep.ID, Flag: ep.Flag}
	post("play", "", play, 401)
	raw := post("play", token, play, 200)
	var result struct{ Streams []stream }
	if bytes.Contains(raw, []byte("private")) || json.Unmarshal(raw, &result) != nil || len(result.Streams) != 2 {
		t.Fatal(string(raw))
	}
	for _, st := range result.Streams {
		if len(st.Headers) != 2 || st.Headers["User-Agent"] != "TV/1" || st.Headers["Referer"] != "https://watch.example/" {
			t.Fatal(st)
		}
	}
	query.Episode, query.EpisodeID, query.Position, query.Duration = ep.Name, ep.ID, 100, 100
	post("progress", token, query, 200)
	if !cat.Watch.History()[0].Finished {
		t.Fatal("completion lost")
	}
	if state := post("state", token, request{}, 200); bytes.Contains(state, []byte("private")) || bytes.Contains(state, []byte("watch.example")) {
		t.Fatal(string(state))
	}
}

func TestTVRouteAlternates(t *testing.T) {
	var eps []episode
	var routes []tvbox.PlayRoute
	line := func(flag string, names ...string) {
		r := tvbox.PlayRoute{Flag: flag}
		for i, name := range names {
			raw := "https://cdn.example/movie.mp4"
			if flag == "plugin" {
				raw = "private-value"
			}
			if flag == "lan" {
				raw = "https://10.0.0.1/movie.mp4"
			}
			r.Episodes = append(r.Episodes, tvbox.Episode{Name: name, URL: raw})
			eps = append(eps, episode{ID: flag + name, Name: name, Flag: flag, Route: len(routes) + 1, index: i, value: raw, generated: flag == "generated"})
		}
		routes = append(routes, r)
	}
	line("first", "第01集", "第02集")
	line("partial", "2", "3")
	line("duplicate", "02", "第2集")
	line("plugin", "02")
	line("网盘", "02")
	line("lan", "02")
	line("generated", "02")
	line("trailer", "第02集预告")
	line("bonus", "花絮2")
	line("one", "第1集")
	line("four", "第4集")
	line("movie", "正片")
	line("film", "HD")
	linkRoutes(eps, routes)
	if !slices.Equal(eps[0].Alternates, []string{"one第1集"}) || !slices.Equal(eps[1].Alternates, []string{"partial2"}) || !slices.Equal(eps[2].Alternates, []string{"first第02集"}) {
		t.Fatal(eps[0].Alternates, eps[1].Alternates, eps[2].Alternates)
	}
	for _, ep := range eps {
		switch ep.Flag {
		case "网盘", "generated", "four", "trailer", "bonus":
			if len(ep.Alternates) != 0 {
				t.Error(ep.Name, ep.Alternates)
			}
		}
	}
	if !slices.Equal(eps[len(eps)-2].Alternates, []string{"filmHD"}) {
		t.Fatal("movie fallback lost")
	}
	h := tvbox.HistoryEntry{RouteFlag: "removed", EpisodeName: "第02集"}
	if resumeEpisode(eps[2:4], h) != "partial2" || resumeEpisode(eps, h) != "" {
		t.Fatal("route recovery")
	}
}

func TestTVSwitchAndResumePartialRoute(t *testing.T) {
	cat := fixtureCatalog(t)
	reader := tvbox.NewSpiderReader(func(_ context.Context, op, value, flag string) (string, error) {
		switch op {
		case "search":
			return `{"list":[{"vod_id":"42","vod_name":"Film"}]}`, nil
		case "detail":
			return `{"list":[{"vod_id":"42","vod_name":"Film","vod_play_from":"A$$$B","vod_play_url":"01$private1#02$private2$$$第2集$https://cdn.example/b.mp4"}]}`, nil
		case "play":
			if flag == "A" && value == "private2" {
				return `{"url":"https://cdn.example/a.mp4"}`, nil
			}
			if flag == "B" && value == "https://cdn.example/b.mp4" {
				return `{"url":["HD","https://cdn.example/b.mp4"],"header":{"User-Agent":"TV/1"}}`, nil
			}
		}
		return "", invalid
	})
	cat.Sources[0].Open = func(context.Context) (*tvbox.Client, error) { return reader, nil }
	srv, post := startTest(t, t.TempDir(), cat)
	token := pairToken(t, post("pair", "", request{Name: "TV", Code: srv.NewCode()}, 200))
	q := request{Site: "a", ID: "42", Keyword: "film"}
	post("search", token, q, 200)
	var detail struct {
		Episodes          []episode
		ResumeID, Quality string
		Position          int
	}
	load := func() {
		t.Helper()
		b := post("detail", token, q, 200)
		if bytes.Contains(b, []byte("private")) || bytes.Contains(b, []byte("cdn.example")) || json.Unmarshal(b, &detail) != nil || len(detail.Episodes) != 3 {
			t.Fatal(string(b))
		}
	}
	load()
	a, b := detail.Episodes[1], detail.Episodes[2]
	if !slices.Equal(a.Alternates, []string{b.ID}) {
		t.Fatal(a.Alternates)
	}
	post("play", token, request{Site: "a", ID: a.ID, Flag: a.Flag}, 200)
	progress := request{Site: "a", ID: "42", Episode: a.Name, EpisodeID: a.ID, Position: 24, Duration: 100}
	post("progress", token, progress, 200)
	next := request{Site: "a", ID: a.Alternates[0], Flag: b.Flag}
	if !bytes.Contains(post("play", token, next, 200), []byte(`"User-Agent":"TV/1"`)) {
		t.Fatal("missing per-line headers")
	}
	post("progress", token, progress, 422)
	progress.Episode, progress.EpisodeID, progress.Quality, progress.Position = b.Name, b.ID, "HD", 37
	post("progress", token, progress, 200)
	load()
	if detail.ResumeID != detail.Episodes[2].ID || detail.Position != 37 || detail.Quality != "HD" {
		t.Fatal(detail)
	}
	post("play", token, next, 422)
}
