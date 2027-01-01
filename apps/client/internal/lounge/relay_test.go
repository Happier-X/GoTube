package lounge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type fixtureMedia func(*http.Request) (*http.Response, error)

func (f fixtureMedia) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestTVRelayScope(t *testing.T) {
	for _, addr := range []string{"10.0.0.1:443", "[::1]:443", "100.64.1.2:443", "[::ffff:192.168.2.1]:443", "8.8.8.8:80", "[fc00::1]:443", "[2002::1]:443"} {
		if publicSocket(addr) {
			t.Error(addr)
		}
	}
	if !publicSocket("8.8.8.8:443") {
		t.Fatal("public address")
	}
	cat := fixtureCatalog(t)
	calls := 0
	cat.media = &http.Client{Transport: fixtureMedia(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("forwarded credentials")
		}
		body := "#EXTM3U\nseg.ts\n"
		if r.URL.Path == "/seg.ts" {
			body = "fixture"
		} else if r.URL.Path != "/file.mp4" {
			t.Error(r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), ContentLength: int64(len(body)), Request: r}, nil
	})}
	srv, post := startTest(t, t.TempDir(), cat)
	pair := func() string { return pairToken(t, post("pair", "", request{Name: "TV", Code: srv.NewCode()}, 200)) }
	token, other := pair(), pair()
	q := request{Site: "a", ID: "42", Keyword: "film"}
	post("search", token, q, 200)
	var detail struct{ Episodes []episode }
	if json.Unmarshal(post("detail", token, q, 200), &detail) != nil {
		t.Fatal("detail")
	}
	ep := detail.Episodes[0]
	var play struct{ Streams []stream }
	if json.Unmarshal(post("play", token, request{Site: "a", Flag: ep.Flag, ID: ep.ID}, 200), &play) != nil {
		t.Fatal("play")
	}
	get := func(token, path string, code int) string {
		t.Helper()
		req := httptest.NewRequest("GET", "https://localhost"+path, nil)
		req.RemoteAddr = "127.0.0.1:1234"
		req.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != code {
			t.Fatalf("status %d want %d", w.Code, code)
		}
		return w.Body.String()
	}
	root := play.Streams[0].Relay
	get("", root, 401)
	get(other, root, 404)
	get(token, root+"?url=ignored", 404)
	lines := strings.Split(get(token, root, 200), "\n")
	if len(lines) < 2 {
		t.Fatal(lines)
	}
	seg := strings.TrimSuffix(root, "stream") + lines[1]
	if got := get(token, seg, 200); got != "fixture" {
		t.Fatal(got)
	}
	get(token, seg+"x", 404)
	get(other, seg, 404)
	post("detail", token, q, 200)
	get(token, root, 404)
	get(token, seg, 404)
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestTVMediaInterop(t *testing.T) {
	host, cp := os.Getenv("GOTUBE_TV_TEST_IP"), os.Getenv("GOTUBE_TV_MEDIA_CP")
	if host == "" || cp == "" {
		t.Skip("requires LAN test address, org.json and OkHttp JVM dependencies")
	}
	dir := t.TempDir()
	const src = "../../../android-tv/app/src/main/java/com/moontvplus/tv/"
	if out, err := exec.Command("javac", "-encoding", "UTF-8", "-cp", cp, "-d", dir, src+"CompanionClient.java", src+"CompanionMedia.java", "testdata/PairedMedia.java").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	cat := fixtureCatalog(t)
	cat.Sources[0].Site.Headers = map[string]string{"User-Agent": "TV/1"}
	cat.media = &http.Client{Transport: fixtureMedia(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://video.example/low.mp4" || r.Header.Get("Range") != "bytes=2-5" || r.Header.Get("Authorization") != "" || r.UserAgent() != "TV/1" {
			t.Error("incorrect media request")
			return nil, invalid
		}
		return &http.Response{StatusCode: 206, Header: http.Header{"Content-Range": {"bytes 2-5/8"}}, ContentLength: 4, Body: io.NopCloser(strings.NewReader("cdef")), Request: r}, nil
	})}
	srv, err := Start(t.TempDir(), host+":0", cat)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "java", "-cp", dir+string(os.PathListSeparator)+cp, "com.moontvplus.tv.PairedMedia", srv.Addr, srv.Fingerprint)
	cmd.Stdin = strings.NewReader(srv.NewCode() + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
}
