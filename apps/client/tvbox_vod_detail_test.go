package main

import (
	"context"
	"net/http"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestLocalSubscriptionInlineEpisodes(t *testing.T) {
	const video = `"vod_id":"7","vod_name":"心诉"`
	const search = `{"list":[{` + video + `,"vod_year":"2026","vod_play_from":"正片","vod_play_url":"第4集$https://cdn.example/4.mp4"}]}`
	for _, tc := range []struct{ name, detail, want string }{
		{"empty", `{"list":[{` + video + `}]}`, "https://cdn.example/4.mp4"},
		{"fresh", `{"list":[{` + video + `,"vod_play_url":"第4集$https://cdn.example/new.mp4"}]}`, "https://cdn.example/new.mp4"},
		{"different year", `{"list":[{` + video + `,"vod_year":"2021"}]}`, ""},
		{"different id", `{"list":[{"vod_id":"8","vod_name":"心诉"}]}`, ""},
		{"different title", `{"list":[{"vod_id":"7","vod_name":"另一部"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := testVOD(t, func(r *http.Request) string {
				switch {
				case r.URL.Host == "lists.example":
					return `{"sites":[{"key":"a","name":"A","type":1,"api":"https://cms.example/vod"}]}`
				case r.URL.Query().Get("wd") == "心诉":
					return search
				case r.URL.Query().Get("ids") == "7":
					return tc.detail
				}
				t.Error(r.URL)
				return ""
			})
			state := tvbox.State{Subscriptions: []tvbox.Subscription{{ID: "sub", URL: "https://lists.example/config"}}}
			r, err := p.search(t.Context(), state, "心诉")
			if err != nil || len(r.groups) != 1 {
				t.Fatal(err, r)
			}
			f, err := p.film(t.Context(), r.hits(r.groups[0])[0])
			if err != nil {
				t.Fatal(err)
			}
			if f.hasEpisodes() != (tc.want != "") || f.hasEpisodes() && f.detail.Routes[0].Episodes[0].URL != tc.want {
				t.Fatal(f.detail.Routes)
			}
		})
	}
}

func TestLocalSpiderInlineRoutes(t *testing.T) {
	const row = `{"vod_id":"7","vod_name":"心诉","vod_play_from":"正片","vod_play_url":"第4集$opaque"}`
	const summary = `{"vod_id":"7","vod_name":"心诉"}`
	site := tvbox.Site{Type: tvbox.SiteSpider}
	for _, tc := range []struct{ name, list, detail, flag string }{
		{"search playlist", row, summary, "正片"},
		{"ambiguous", row + "," + summary, summary, ""},
		{"unreadable", summary, `{"vod_id":"7","vod_name":"心诉","vod_play_url":"第4集$"}`, ""},
		{"drive", row, `{"vod_id":"7","vod_name":"心诉","vod_play_from":"夸克原画"}`, "夸克原画"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			played := false
			c := tvbox.NewSpiderReader(func(_ context.Context, op, value, flag string) (string, error) {
				switch op {
				case "search":
					return `{"list":[` + tc.list + `]}`, nil
				case "detail":
					return tc.detail, nil
				case "play":
					played = value == "opaque" && flag == "正片"
					return `{"url":"https://cdn.example/4.mp4"}`, nil
				}
				t.Fatal(op)
				return "", nil
			})
			page, err := c.Search(t.Context(), site, "心诉", 1)
			if err != nil {
				t.Fatal(err)
			}
			d, err := c.Detail(t.Context(), site, "7")
			if err != nil {
				t.Fatal(err)
			}
			d.UseInlineRoutes(page.InlineRoutes())
			if d.Vod.UnparsedEpisodes != (tc.name == "unreadable") {
				t.Fatal("wrong diagnosis for empty playlist")
			}
			if tc.flag == "" {
				if len(d.Routes) != 0 {
					t.Fatal(d.Routes)
				}
				return
			}
			if len(d.Routes) != 1 || d.Routes[0].Flag != tc.flag {
				t.Fatal(d.Routes)
			}
			line := d.Routes[0]
			if tc.flag == "夸克原画" {
				if len(line.Episodes) != 0 {
					t.Fatal(line)
				}
				return
			}
			if len(line.Episodes) != 1 || line.Episodes[0].Name != "第4集" {
				t.Fatal(line)
			}
			if _, err = c.PlayerResponse(t.Context(), site, line.Flag, line.Episodes[0].URL); err != nil || !played {
				t.Fatal(err, played)
			}
		})
	}
}

func TestLocalSpiderDetailSelection(t *testing.T) {
	const info = `{"vod_id":"7","vod_name":"心诉"}`
	const other = `{"vod_id":"8","vod_name":"其他"}`
	const full = `{"vod_id":"7","vod_name":"心诉","vod_play_from":"正片","vod_play_url":"第4集$opaque"}`
	for _, first := range []string{other, info} {
		c := tvbox.NewSpiderReader(func(_ context.Context, op, value, flag string) (string, error) {
			return `{"list":[` + first + `,` + full + `]}`, nil
		})
		d, err := c.Detail(t.Context(), tvbox.Site{Type: tvbox.SiteSpider}, "7")
		if err != nil || d.Vod.Title != "心诉" || len(d.Routes) != 1 || len(d.Routes[0].Episodes) != 1 || d.Routes[0].Episodes[0].URL != "opaque" {
			t.Errorf("%+v %v", d, err)
		}
	}
}
