package main

import (
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestShortDramaBufferAndExpiry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "viewer")
		details, plays := 0, 0
		c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			q := r.URL.Query()
			if q.Get("id") != "abc" || q.Get("provider") != "dongpian" {
				t.Fatal("crossed source or show")
			}
			switch q.Get("action") {
			case "detail":
				details++
				return updateResponse(200, `{"code":200,"data":{"id":"abc","title":"剧","episodes":[{"number":1,"token":"a"},{"number":2,"token":"b"},{"number":3,"token":"c"}]}}`), nil
			case "playback":
				plays++
				return updateResponse(200, fmt.Sprintf(`{"code":200,"data":{"url":"https://cdn.example/%s.mp4"}}`, q.Get("token"))), nil
			}
			t.Fatal("unexpected request")
			return nil, nil
		})
		first, err := c.shortDramaEpisode(t.Context(), searchResult{Source: shortDramaSource, ID: "dongpian:abc", short: true}, 0)
		if err != nil || !hasPlaybackEpisode(first, 0) || hasPlaybackEpisode(first, 1) {
			t.Fatal(first, err)
		}
		next, ok := c.preloadDetail(t.Context(), first, 1)
		if !ok || next.Episodes[1] != "https://cdn.example/b.mp4" || hasPlaybackEpisode(first, 1) || details != 1 || plays != 2 {
			t.Fatal(ok, next, details, plays)
		}
		wrong := first
		wrong.ID = "dongpian:other"
		if _, ok := c.preloadDetail(t.Context(), wrong, 1); ok {
			t.Fatal("wrong show")
		}
		time.Sleep(5 * time.Minute)
		if _, ok := c.preloadDetail(t.Context(), first, 2); ok || details != 1 || plays != 2 {
			t.Fatal("speculative refresh on expiry")
		}
		third, err := c.shortDramaEpisode(t.Context(), first, 2)
		if err != nil || third.Episodes[2] != "https://cdn.example/c.mp4" || details != 2 || plays != 3 {
			t.Fatal(third, err, details, plays)
		}
		c.setToken("")
		if _, ok := c.preloadDetail(t.Context(), first, 1); ok || details != 2 || plays != 3 {
			t.Fatal("cache available after logout")
		}
	})
}

func TestShortDramaEmptySlotsFollowVisibleEpisodes(t *testing.T) {
	d := searchResult{Source: shortDramaSource, ID: "dongpian:abc", Title: "剧", short: true, Episodes: []string{"https://cdn.example/1.mp4", "", ""}}
	v := newEpisodeView(&d, 0)
	v.history, v.identity = newEpisodeHistory(nil, "site", "user"), progressIdentity(&d)
	b := episodeBuffer{target: -1, current: d, staged: ui.NewSignal[*preparedEpisode](nil)}
	b.retarget(0, v)
	if b.target != 1 {
		t.Fatal("unresolved slot was skipped", b.target)
	}
	v.hidden.Set(map[int]bool{1: true})
	b.retarget(0, v)
	if b.target != 2 {
		t.Fatal("hidden episode not skipped")
	}
	v.history.checkpoint(&d, 2, 18)
	b.retarget(0, v)
	if b.target != -1 {
		t.Fatal("must preserve saved position")
	}
}

func TestShortDramaRefreshTokenOnce(t *testing.T) {
	for _, mode := range []string{"updated", "unchanged", "different episode", "preload"} {
		t.Run(mode, func(t *testing.T) {
			c := newAPIClient("https://site.example", "viewer")
			details, plays := 0, 0
			c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
				q := r.URL.Query()
				if q.Get("action") == "detail" {
					details++
					token, number := "old", 1
					if details > 1 && mode != "unchanged" {
						token = "new"
					}
					if details > 1 && mode == "different episode" {
						number = 2
					}
					return updateResponse(200, fmt.Sprintf(`{"code":200,"data":{"title":"剧","episodes":[{"number":%d,"token":"%s"}]}}`, number, token)), nil
				}
				plays++
				if q.Get("token") == "old" {
					return updateResponse(200, `{"code":500,"error":"过期"}`), nil
				}
				return updateResponse(200, `{"code":200,"data":{"url":"https://cdn.example/1.mp4"}}`), nil
			})
			item, err := c.shortDramaDetailResult(t.Context(), "dongpian:abc")
			if err != nil {
				t.Fatal(err)
			}
			_, err = c.resolveDramaEpisode(t.Context(), item, 0, mode == "preload")
			switch mode {
			case "updated":
				if err != nil || details != 2 || plays != 2 {
					t.Fatal(err, details, plays)
				}
			case "preload":
				if err == nil || details != 1 || plays != 1 {
					t.Fatal(err, details, plays)
				}
			default:
				if err == nil || details != 2 || plays != 1 {
					t.Fatal(err, details, plays)
				}
			}
		})
	}
}
