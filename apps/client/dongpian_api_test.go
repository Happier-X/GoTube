package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Check the client-to-site envelope before simulating provider responses.
func dpSiteMock(t *testing.T, handle updateRoundTrip) http.RoundTripper {
	return updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != "https://site.example.org/api/dongpian" || r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("X-AI-Movie-Signature") != "" {
			t.Fatal("invalid site request")
		}
		var req struct {
			Path string
			Body json.RawMessage
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Path == "" {
			t.Fatal("missing operation")
		}
		method := "GET"
		if string(req.Body) != "null" {
			method = "POST"
		}
		upstream, err := http.NewRequestWithContext(r.Context(), method, dpOrigin+"/v1/"+req.Path, bytes.NewReader(req.Body))
		if err != nil {
			t.Fatal(err)
		}
		return handle(upstream)
	})
}
func TestDPRejectInvalidHomeResponse(t *testing.T) {
	c := newDPClient(newAPIClient("https://site.example.org", "fixture"))
	c.site.http.Transport = dpSiteMock(t, func(*http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		io.WriteString(w, `{"error":{"code":"invalid_request_signature"}}`)
		return w.Result(), nil
	})
	if _, _, err := c.browse(t.Context(), "", "home", ""); !errors.Is(err, errDPResponse) {
		t.Fatal("an error response must not validate a replacement key")
	}
}

func TestDPRetryPolicy(t *testing.T) {
	for _, test := range []struct {
		code  int
		post  bool
		want  error
		count int
	}{
		{503, false, nil, 2}, {502, true, errDPTemporary, 1}, {424, false, errDPSignature, 1}, {403, false, errDPAuth, 1},
	} {
		c := newDPClient(newAPIClient("https://site.example.org", "fixture"))

		attempts := 0
		c.site.http.Transport = dpSiteMock(t, func(r *http.Request) (*http.Response, error) {
			attempts++

			w := httptest.NewRecorder()
			if attempts == 1 {
				w.WriteHeader(test.code)
			}
			if test.code == 424 {
				io.WriteString(w, `{"error":{"code":"invalid_request_signature"}}`)
			}
			return w.Result(), nil
		})
		var body any
		if test.post {
			body = map[string]string{"ticket": "test"}
		}
		_, err := c.read(t.Context(), dpOrigin+"/v1/test", body, false, 1024)
		if !errors.Is(err, test.want) || attempts != test.count {
			t.Fatalf("status %d: %v after %d", test.code, err, attempts)
		}
	}
}

func TestDPDirectCatalog(t *testing.T) {
	c := newDPClient(newAPIClient("https://site.example.org", "fixture"))
	c.site.http.Transport = dpSiteMock(t, func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Host != "www.dongpian.ai" {
			t.Fatal(r.URL)
		}
		q := r.URL.Query()
		switch r.URL.Path {
		case "/v1/feed/home":
			io.WriteString(w, `{"sections":[{"cards":[{"variant_id":"film","title":"心诉","year":2026,"poster_url":"https://img.example.org/p.jpg"}]}],"meta":{"next_cursor":"abc"}}`)
		case "/v1/browse/catalog":
			if q.Get("q") != "心诉 &" || q.Get("page") != "2" {
				t.Fatal(q)
			}
			io.WriteString(w, `{"cards":[{"selected_variant_id":"film","title":"心诉"}],"pagination":{"has_more":true}}`)
		case "/v1/watch-calendar":
			io.WriteString(w, `{"days":[{"groups":{"series":{"preview":[{"title":"心诉","id":"film"}]}}}]}`)
		case "/v1/short-drama/feed":
			io.WriteString(w, `{"items":[{"card":{"default_variant_id":"film","title":"心诉"}}]}`)
		case "/v1/catalog/film/detail":
			io.WriteString(w, `{"card":{"id":"film","title":"心诉"}}`)
		case "/v1/catalog/film/episodes":
			if q.Get("offset") == "0" {
				io.WriteString(w, `{"episodes":[{"locked":true},{"token":"two"}],"episode_pagination":{"has_more":true}}`)
			} else if q.Get("offset") == "2" {
				io.WriteString(w, `{"episodes":[{"token":"three"},{"token":"four","title":"第4集"}]}`)
			} else {
				t.Fatal(q)
			}
		default:
			t.Fatal(r.URL)
		}
		return w.Result(), nil
	})
	for _, test := range []struct{ channel, keyword, cursor, next string }{{"home", "", "", "abc"}, {"short", "", "", ""}, {"calendar", "", "", ""}, {"", "心诉 &", "2", "3"}} {
		items, next, err := c.browse(t.Context(), test.keyword, test.channel, test.cursor)
		if err != nil || len(items) != 1 || items[0].ID != "film" || next != test.next {
			t.Fatal(test, items, next, err)
		}
	}
	d, err := c.detail(t.Context(), "film")
	if err != nil || len(d.Routes) != 6 || len(d.Routes[0].Episodes) != 3 || d.Routes[5].Episodes[2].Index != 3 {
		t.Fatal(d, err)
	}
}
func TestDPDirectLines(t *testing.T) {
	c := newDPClient(newAPIClient("https://site.example.org", "fixture"))
	var tickets []string
	c.site.http.Transport = dpSiteMock(t, func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Header.Get("X-AI-Movie-Signature") != "" {
			t.Fatal("unexpected credentials")
		}
		switch r.URL.Path {
		case "/v1/playback/resolve/four":
			lines := []any{}
			for i := 0; i < 34; i++ {
				provider, raw := "bytevod-lv3", fmt.Sprintf("resolve://ticket%d", i)
				if i == 1 {
					provider, raw = "cdn", "https://cdn.example.org/v.m3u8"
				}
				lines = append(lines, map[string]any{"id": fmt.Sprint(i), "label": "同名", "provider_id": provider, "url": raw})
			}
			json.NewEncoder(w).Encode(map[string]any{"current_episode": map[string]string{"id": "four"}, "line_options": lines})
		case "/v1/playback/resolve-line":
			var req struct{ Ticket string }
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Fatal("invalid resolve")
			}
			tickets = append(tickets, req.Ticket)
			if req.Ticket == "ticket33" {
				io.WriteString(w, `{"line":{"url":"https://cdn.example.org/34.mp4"}}`)
			} else {
				w.WriteHeader(503)
			}
		default:
			t.Fatal(r.URL)
		}
		return w.Result(), nil
	})
	d := dpFixture()
	v, s, err := c.video(t.Context(), d, 0, 0, "", "")
	if err != nil || len(s.Qualities) != 34 || len(tickets) != 3 || v.media != "https://cdn.example.org/v.m3u8" || len(s.Routes) != 3 {
		t.Fatal(v, s, tickets, err)
	}
	v, s, err = c.video(t.Context(), d, 0, 0, s.Qualities[33].URL, "")
	if err != nil || len(tickets) != 4 || tickets[3] != "ticket33" || v.media != "https://cdn.example.org/34.mp4" || s.Selected != s.Qualities[33].URL {
		t.Fatal(v, s, err)
	}
	_, _, err = c.video(t.Context(), d, 5, 0, "", "")
	if err != nil || len(tickets) != 4 {
		t.Fatal(err, tickets)
	}
}
func TestDPDirectScope(t *testing.T) {
	c := newDPClient(newAPIClient("https://site.example.org", "fixture"))
	c.site.http.Transport = dpSiteMock(t, func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.URL.Path == "/v1/danmuku/episodes/four/source" {
			io.WriteString(w, `{"status":"ready","manifest_url":"https://cdn.example.org/manifest"}`)
		} else {
			w.WriteHeader(403)
		}
		return w.Result(), nil
	})
	c.assets.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		if r.Header.Get("Cookie") != "" || r.Header.Get("X-AI-Movie-Signature") != "" || r.URL.Host != "cdn.example.org" {
			t.Fatal("media scope")
		}
		if r.URL.Path == "/manifest" {
			io.WriteString(w, `{"timebase":"ms","windows":[{"url":"seg"}]}`)
		} else {
			io.WriteString(w, `{"items":[[1200,1,0,0,"一"],{"text":"二","time_ms":2200}]}`)
		}
		return w.Result(), nil
	})
	if _, _, err := c.browse(t.Context(), "", "home", ""); !errors.Is(err, errDPAuth) {
		t.Fatal(err)
	}
	if _, err := c.cover(t.Context(), "https://127.0.0.1/admin"); err == nil {
		t.Fatal("local asset accepted")
	}
	b, err := c.comments(t.Context(), "four")
	if err != nil || len(b.items) != 2 || b.items[1].Second != 2 {
		t.Fatal(b, err)
	}
}
