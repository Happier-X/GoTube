package lounge

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPairedCaptionSearch(t *testing.T) {
	cat := fixtureCatalog(t)
	var archive bytes.Buffer
	z := zip.NewWriter(&archive)
	f, err := z.Create("Film.srt")
	if err != nil {
		t.Fatal(err)
	}
	io.WriteString(f, "1\n00:00:01,100 --> 00:00:03,000\n你好\n")
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	cat.media = &http.Client{Transport: fixtureMedia(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected credentials")
		}
		var body string
		switch r.URL.Host + r.URL.Path {
		case "every.film/api/v1/search":
			body = "{}"
		case "subf2m.co/subtitles/searchbytitle":
			if r.URL.Query().Get("query") != "Film" {
				t.Error("wrong title")
			}
			body = `<div class="title"> <a href="/subtitles/film">Film  (1999) </a> </div>`
		case "subf2m.co/subtitles/film/chinese-bg-code":
			body = `<li class='item '><ul class='scrolllist'><li>Film</li></ul><a class='download icon-download' href='/subtitles/film/chinese-bg-code/100'></a></li>`
		case "subf2m.co/subtitles/film/english":
		case "subf2m.co/subtitles/film/chinese-bg-code/100/download":
			body = archive.String()
		default:
			t.Error(r.URL.Host, r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
	})}
	srv, post := startTest(t, t.TempDir(), cat)
	pair := func() string { return pairToken(t, post("pair", "", request{Name: "TV", Code: srv.NewCode()}, 200)) }
	token, other := pair(), pair()
	q := request{Site: "a", ID: "42", Keyword: "film"}
	post("search", token, q, 200)
	var detail struct{ Episodes []episode }
	if json.Unmarshal(post("detail", token, q, 200), &detail) != nil || len(detail.Episodes) == 0 {
		t.Fatal("detail")
	}
	ep := detail.Episodes[0]
	var data struct{ Streams []stream }
	play := func() {
		if json.Unmarshal(post("play", token, request{Site: "a", Flag: ep.Flag, ID: ep.ID}, 200), &data) != nil || len(data.Streams) == 0 {
			t.Fatal("play")
		}
	}
	play()
	prefix := strings.TrimSuffix(data.Streams[0].Relay, "stream")
	get := func(device, leaf string, status int) string {
		t.Helper()
		req := httptest.NewRequest("GET", "https://localhost"+prefix+leaf, nil)
		req.RemoteAddr = "127.0.0.1:8000"
		req.Header.Set("Authorization", "Bearer "+device)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("unexpected status %d for %s", w.Code, leaf)
		}
		return w.Body.String()
	}
	get(other, "subtitles", 404)
	get(token, "caption-fake.vtt", 404)
	body := get(token, "subtitles", 200)
	var results []captionResult
	if strings.Contains(body, "https:") || json.Unmarshal([]byte(body), &results) != nil || len(results) != 1 {
		t.Fatalf("results %s", body)
	}
	file := results[0].File
	get(other, file, 404)
	if got := get(token, file, 200); !strings.Contains(got, "WEBVTT\n\n00:00:01.100 --> 00:00:03.000\n你好") {
		t.Fatal(got)
	}
	play()
	get(token, file, 404)
	get(token, "subtitles", 404)
}

func TestCaptionEpisode(t *testing.T) {
	s := captionSearch{episode: episode{film: item{Title: "Film"}, Name: "第 07 集", Number: 1}}
	if q := s.query(); !q.IsTV || q.Episode != 7 || q.Season != 1 {
		t.Fatal(q)
	}
	s.episode.generated = true
	if s.query().Episode != 0 {
		t.Fatal("guessed episode")
	}
}
