package lounge

import (
	"bytes"
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestCrossSiteIdentity(t *testing.T) {
	original := item{Title: "Film", year: "2024", douban: "42"}
	for _, v := range []tvbox.Vod{
		{Title: "Film 2"}, {Title: "Film", Year: "2023"}, {Title: "Film", DoubanID: "43"},
		{Title: "Film", Folder: true}, {Title: "Film", Action: "LoginShow"},
	} {
		if original.matches(v) {
			t.Fatalf("unexpected match: %+v", v)
		}
	}
}

func TestElsewhereAndLogin(t *testing.T) {
	cat := fixtureCatalog(t)
	var logged atomic.Bool
	reader := tvbox.NewSpiderReader(func(_ context.Context, op, value, flag string) (string, error) {
		switch op {
		case "search":
			if value == "Film" {
				return `{"list":[{"vod_id":"77","vod_name":"Film"}]}`, nil
			}
		case "detail":
			return `{"list":[{"vod_id":"77","vod_name":"Film","vod_play_from":"夸克$$$B","vod_play_url":"First$disk$$$Other$value#First$correct"}]}`, nil
		case "play":
			if value == "disk" && !logged.Load() {
				return `{"msg":"请先登录 private","url":""}`, nil
			}
			if value == "correct" || value == "disk" {
				return `{"data":{"url":"https://cdn.example/b.mp4","subs":[{"url":"https://cdn.example/a.SRT?x=1"},{"url":"http://cdn.example/a.srt"},{"url":"https://tv.local/b.ass"},{"url":"https://cdn.example/b.ass@Cookie=private"}]}}`, nil
			}
		}
		return "", invalid
	})
	b := cat.Sources[0]
	b.ID = "b"
	b.Open = func(context.Context) (*tvbox.Client, error) { return reader, nil }
	cat.Sources = append(cat.Sources, b)
	srv, post := startTest(t, t.TempDir(), cat)
	token := pairToken(t, post("pair", "", request{Name: "TV", Code: srv.NewCode()}, 200))
	q := request{Site: "a", ID: "42", Keyword: "Film"}
	post("search", token, q, 200)
	var d struct {
		Episodes []episode
		MatchID  string
		Item     item
	}
	if json.Unmarshal(post("detail", token, q, 200), &d) != nil {
		t.Fatal("detail")
	}
	first := d.Episodes[0]
	q = request{Site: "a", ID: first.ID, Flag: first.Flag}
	post("play", token, q, 200)
	post("elsewhere", "", q, 401)
	q.Exclude = []string{"b"}
	post("elsewhere", token, q, 422)
	q.Exclude = nil
	raw := post("elsewhere", token, q, 200)
	if json.Unmarshal(raw, &d) != nil || len(d.Episodes) != 3 || d.MatchID != d.Episodes[2].ID || d.Item.Site != "b" || d.Item.ID != "77" {
		t.Fatal(string(raw))
	}
	post("play", token, q, 422)
	raw = post("play", token, request{Site: "b", ID: d.MatchID, Flag: "B"}, 200)
	var res struct{ Subtitles []subtitle }
	if json.Unmarshal(raw, &res) != nil || len(res.Subtitles) != 1 || res.Subtitles[0].Format != "srt" || bytes.Contains(raw, []byte("private")) {
		t.Fatal(string(raw))
	}
	post("progress", token, request{Site: "a", ID: "42", EpisodeID: first.ID, Episode: "First", Position: 30}, 422)
	post("progress", token, request{Site: "b", ID: "77", EpisodeID: d.MatchID, Episode: "First", Position: 31}, 200)
	if h, ok := cat.Watch.LookupHistory("b", "77"); !ok || h.EpisodeIdx != 1 || h.RouteFlag != "B" {
		t.Fatal(h)
	}
	disk := request{Site: "b", ID: d.Episodes[0].ID, Flag: "夸克"}
	raw = post("play", token, disk, 200)
	if !bytes.Contains(raw, []byte("loginRequired")) || bytes.Contains(raw, []byte("private")) {
		t.Fatal(string(raw))
	}
	logged.Store(true)
	if !bytes.Contains(post("play", token, disk, 200), []byte("b.mp4")) {
		t.Fatal("retry")
	}
}
