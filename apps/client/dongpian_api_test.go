package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDongpianAPIGateway(t *testing.T) {
	c, err := newDPClient("https://DP.example.org/", "test pass")
	if err != nil || c.origin != "https://dp.example.org" {
		t.Fatal(err)
	}
	ctx := t.Context()
	var logins, plays, closed int
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		q := r.URL.Query()
		if r.URL.Host != "dp.example.org" {
			t.Fatal("wrong host")
		}
		if r.URL.Path != "/login" && r.Header.Get("Cookie") != "mydouyin_web=test-session" {
			t.Fatal("missing web session")
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /login":
			var body struct{ Password string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Password != "test pass" {
				t.Fatal("login body")
			}
			logins++
			w.Header().Add("Set-Cookie", "mydouyin_web=test-session; HttpOnly; Path=/; Secure")
			w.WriteHeader(204)
		case "GET /api/v1/modes/dongpian/feed":
			if q.Get("channel") != "home" {
				t.Fatal(q)
			}
			io.WriteString(w, `{"hero":{"id":"1","title":"心诉","cover":"/api/v1/image?url=a"},"shelves":[{"items":[{"id":"1","title":"心诉"},{"id":"2","title":"第二部"}]}],"hasMore":true,"nextCursor":"c+2"}`)
		case "GET /api/v1/image":
			io.WriteString(w, "cover")
		case "GET /api/v1/search":
			if q.Get("mode") != "dongpian" || q.Get("q") != "心诉 &" || q.Get("cursor") != "c+2" {
				t.Fatal(q)
			}
			io.WriteString(w, `{"sections":[{"source":"dongpian","items":[{"id":"1","title":"心诉"}],"nextCursor":"3"}]}`)
		case "GET /api/v1/modes/dongpian/detail":
			if q.Get("id") != "1" {
				t.Fatal(q)
			}
			io.WriteString(w, `{"card":{"id":"1","title":"心诉"},"routes":[{"id":"auto","name":"智能优选","episodes":[{"id":"locked","locked":true},{"id":"token|4","title":"第4集","index":3}]},{"id":"route-S","name":"官方S","episodes":[{"id":"token|4","title":"第4集","index":3}]}]}`)
		case "POST /api/v1/play":
			var req struct {
				ID, Source, RouteID, EpisodeID, Quality string
				EpisodeIndex                            int
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ID != "1" || req.Source != "dongpian" || req.EpisodeIndex != 3 || req.EpisodeID != "token|4" {
				t.Fatal(req)
			}
			if plays == 0 && (req.RouteID != "auto" || req.Quality != "") || plays == 1 && (req.RouteID != "route-S" || req.Quality != "line:33") {
				t.Fatal(req)
			}
			var qualities []map[string]any
			for n := 0; n < 34; n++ {
				qualities = append(qualities, map[string]any{"id": fmt.Sprintf("line:%d", n), "label": "同名资源", "active": n == 33*plays})
			}
			plays++
			json.NewEncoder(w).Encode(map[string]any{"sessionId": fmt.Sprintf("sess-%d", plays), "streamUrl": "/media/s/path/stream.m3u8?u=a%2Fb", "qualities": qualities, "routes": []map[string]any{{"id": "route-S", "name": "官方S", "active": true}}, "danmaku": map[string]any{"supported": true, "endpoint": "/api/v1/danmaku?source=dongpian&id=1%7C4&ep=3"}})
		case "GET /api/v1/danmaku":
			if q.Get("seg") == "1" {
				io.WriteString(w, `{"items":[{"text":"弹幕","timeSec":361.5}]}`)
			} else {
				io.WriteString(w, `{"items":[]}`)
			}
		case "DELETE /api/v1/play/sess-1":
			closed++
		default:
			t.Fatalf("unexpected request %s", r.URL.Path)
		}
		return w.Result(), nil
	})
	items, next, err := c.browse(ctx, "", "home", "")
	if err != nil || len(items) != 2 || next != "c+2" {
		t.Fatalf("feed: %+v %s %v", items, next, err)
	}
	if b, err := c.cover(ctx, items[0].CoverURL); err != nil || string(b) != "cover" {
		t.Fatal(err)
	}
	items, next, err = c.browse(ctx, "心诉 &", "", next)
	if err != nil || len(items) != 1 || next != "3" {
		t.Fatal(err)
	}
	d, err := c.detail(ctx, items[0].ID)
	if err != nil || len(d.Routes) != 2 || len(d.Routes[0].Episodes) != 1 {
		t.Fatal(d, err)
	}
	ep := d.Routes[0].Episodes[0]
	s, err := c.play(ctx, d.Vod.ID, d.Routes[0].Flag, ep, ep.Index, "")
	if err != nil || len(s.Qualities) != 34 || s.Selected != "line:0" || s.Route != "官方S" || len(s.Routes) != 1 || s.URL != "https://dp.example.org/media/s/path/stream.m3u8?u=a%2Fb" || s.Headers["Cookie"] != "mydouyin_web=test-session" {
		t.Fatal("auto", err)
	}
	batch, err := c.comments(ctx, s.Danmaku, 420)
	if err != nil || len(batch.items) != 1 || batch.items[0].Second != 361 {
		t.Fatal(batch, err)
	}
	c.closePlay(ctx, s.SessionID)
	s, err = c.play(ctx, d.Vod.ID, d.Routes[1].Flag, ep, ep.Index, s.Qualities[33].URL)
	if err != nil || s.Selected != "line:33" || plays != 2 || logins != 1 || closed != 1 {
		t.Fatal("explicit quality", err)
	}
}

func TestDongpianAPIBoundaries(t *testing.T) {
	for _, raw := range []string{"http://example.org", "https://127.0.0.1", "https://user@example.org", "https://example.org/path", "https://example.org?secret=x", "https://example.org:8443"} {
		if _, err := newDPClient(raw, ""); err == nil {
			t.Fatal(raw)
		}
	}
	c, err := newDPClient("https://dp.example.org", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"//evil.org/media/file", "https://evil.org/media/file", "/media/../login", "/media/%2E%2E/login", "/media/%252e%252e/login", "/api/v1/play", "/media/\\..\\login"} {
		if c.endpoint(raw, "/media/") != "" {
			t.Fatal(raw)
		}
	}
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "dp.example.org" || r.Header.Get("Cookie") != "" {
			t.Fatal("unexpected redirect or authentication")
		}
		w := httptest.NewRecorder()
		http.Redirect(w, r, "https://other.example.org/", 302)
		return w.Result(), nil
	})
	if _, _, err = c.browse(t.Context(), "", "", ""); err == nil {
		t.Fatal("accepted redirect")
	}
}
