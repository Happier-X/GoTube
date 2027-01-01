package lounge

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func startTest(t *testing.T, dir string, cat *Catalog) (*Server, func(string, string, any, int) []byte) {
	t.Helper()
	srv, err := Start(dir, "127.0.0.1:0", cat)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(srv.Close)
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true, VerifyConnection: func(cs tls.ConnectionState) error {
		if fmt.Sprintf("%X", sha256.Sum256(cs.PeerCertificates[0].Raw)) != srv.Fingerprint {
			return errors.New("wrong pin")
		}
		return nil
	}}}
	t.Cleanup(transport.CloseIdleConnections)
	client := http.Client{Transport: transport, Timeout: 5 * time.Second}
	return srv, func(path, token string, q any, want int) []byte {
		t.Helper()
		raw, _ := json.Marshal(q)
		req, err := http.NewRequest(http.MethodPost, "https://"+srv.Addr+"/v1/"+path, bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s: %v, status %d want %d", path, err, res.StatusCode, want)
		}
		return b
	}
}

func pairToken(t *testing.T, b []byte) string {
	var r struct{ Token string }
	if json.Unmarshal(b, &r) != nil || r.Token == "" {
		t.Fatal("missing token")
	}
	return r.Token
}

func TestPairPersistenceAndRevocation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "profile")
	cat := &Catalog{Watch: tvbox.NewStore("")}
	srv, post := startTest(t, dir, cat)
	post("state", "", struct{}{}, 401)
	q := map[string]string{"name": "living room", "code": "bad"}
	srv.NewCode()
	for range 5 {
		post("pair", "", q, 403)
	}
	if srv.Code() != "" {
		t.Fatal("unlimited attempts")
	}
	q["code"] = srv.NewCode()
	srv.expiry = time.Now().Add(-time.Second)
	post("pair", "", q, 403)
	q["code"] = srv.NewCode()
	token := pairToken(t, post("pair", "", q, 200))
	post("pair", "", q, 403)
	b, err := os.ReadFile(filepath.Join(dir, "devices.json"))
	if err != nil || bytes.Contains(b, []byte(token)) {
		t.Fatal("invalid device storage", err)
	}
	srv.Close()
	srv2, post := startTest(t, dir, cat)
	if srv2.Fingerprint != srv.Fingerprint || len(srv2.Devices()) != 1 {
		t.Fatal("pairing lost")
	}
	post("state", token, struct{}{}, 200)
	if err := srv2.Revoke(srv2.Devices()[0].ID); err != nil {
		t.Fatal(err)
	}
	post("state", token, struct{}{}, 401)
	q["code"] = srv2.NewCode()
	token = pairToken(t, post("pair", "", q, 200))
	post("unpair", token, struct{}{}, 200)
	post("state", token, struct{}{}, 401)
}

func fixtureCatalog(t *testing.T) *Catalog {
	c := tvbox.NewSpiderReader(func(_ context.Context, op, value, flag string) (string, error) {
		switch op {
		case "home":
			return `{"class":[{"type_id":"private-category","type_name":"Films"}],"filters":{"private-category":[{"key":"area","name":"Location","value":[{"n":"East","v":"private-area"}]}]}}`, nil
		case "category":
			if value == "private-category" && flag == "1\n{\"area\":\"private-area\"}" {
				return `{"page":1,"pagecount":2,"list":[{"vod_tag":"folder","vod_id":"private-folder","vod_name":"Directory"}]}`, nil
			}
			if value == "private-folder" {
				return `{"list":[{"vod_id":"https://private.example/id","vod_name":"Temporary Film"}]}`, nil
			}
		case "search":
			return `{"list":[{"vod_id":"42","vod_name":"Film"}]}`, nil
		case "detail":
			if value == "https://private.example/id" {
				return `{"list":[{"vod_id":"https://private.example/id","vod_name":"Temporary Film","vod_play_from":"line","vod_play_url":"First$private-value"}]}`, nil
			}
			return `{"list":[{"vod_id":"42","vod_name":"Film","vod_play_from":"line","vod_play_url":"First$private-value"}]}`, nil
		case "play":
			if value == "private-value" && flag == "line" {
				return `{"parse":0,"url":["HD","https://video.example/file.mp4",{"name":"SD","url":"https://video.example/low.mp4"}]}`, nil
			}
		}
		return "", invalid
	})
	return &Catalog{Watch: tvbox.NewStore(t.TempDir()), Sources: []Source{{ID: "a", Name: "Demo", Site: tvbox.Site{Key: "test", API: "csp_Demo", Ext: "private-value", Type: tvbox.SiteSpider}, Open: func(context.Context) (*tvbox.Client, error) { return c, nil }}}}
}

func TestBrowseTVDirectories(t *testing.T) {
	cat := fixtureCatalog(t)
	srv, post := startTest(t, t.TempDir(), cat)
	pair := func() string {
		return pairToken(t, post("pair", "", map[string]string{"name": "TV", "code": srv.NewCode()}, 200))
	}
	token, other := pair(), pair()
	query := map[string]any{"site": "a"}
	type page struct {
		Categories []directory
		Items      []item
		More       bool
	}
	read := func() page {
		t.Helper()
		raw := post("search", token, query, 200)
		var p page
		if bytes.Contains(raw, []byte("private")) || json.Unmarshal(raw, &p) != nil {
			t.Fatal(string(raw))
		}
		return p
	}
	home := read()
	if len(home.Categories) != 1 {
		t.Fatal(home)
	}
	query["category"] = home.Categories[0].ID
	post("search", other, query, 422)
	query["filters"] = []int{2}
	post("search", token, query, 422)
	query["filters"] = []int{1}
	category := read()
	if len(category.Categories) != 1 || !category.More {
		t.Fatal(category)
	}
	query["category"] = category.Categories[0].ID
	delete(query, "filters")
	folder := read()
	if len(folder.Items) != 1 || !folder.Items[0].Temporary {
		t.Fatal(folder)
	}
	ref := folder.Items[0]
	post("detail", other, ref, 422)
	post("favorite", token, ref, 422)
	var d struct{ Episodes []episode }
	raw := post("detail", token, ref, 200)
	if bytes.Contains(raw, []byte("private")) || json.Unmarshal(raw, &d) != nil || len(d.Episodes) != 1 {
		t.Fatal(string(raw))
	}
	post("play", token, map[string]string{"site": "a", "id": d.Episodes[0].ID, "flag": "line"}, 200)
	ref.Episode = "First"
	post("progress", token, ref, 422)
	if len(cat.Watch.History())+len(cat.Watch.Favorites()) != 0 {
		t.Fatal("temporary data persisted")
	}
}

func TestTVResumeIdentity(t *testing.T) {
	eps := []episode{{ID: "1", Name: "First", Flag: "A", value: "one"}, {ID: "2", Name: "First", Flag: "A", value: "two", index: 1}}
	h := tvbox.HistoryEntry{EpisodeName: "First", RouteFlag: "A", EpisodeIdx: 1}
	if resumeEpisode(eps, h) != "" {
		t.Fatal("duplicate label")
	}
	h.EpisodeKey = digestJSON("First", "two")
	eps[1].checkpointKey = h.EpisodeKey
	if resumeEpisode(eps, h) != "2" {
		t.Fatal("exact episode lost")
	}
	eps[1].Flag = "B"
	if resumeEpisode(eps, h) != "1" {
		t.Fatal("unique label lost")
	}
	eps[0].generated = true
	if resumeEpisode(eps, h) != "" {
		t.Fatal("unsafe generated label")
	}
}

func TestTVClientInterop(t *testing.T) {
	host, jar := os.Getenv("GOTUBE_TV_TEST_IP"), os.Getenv("GOTUBE_TV_JSON_JAR")
	if host == "" || jar == "" {
		t.Skip("requires LAN test address and JVM org.json")
	}
	dir := t.TempDir()
	classes := "../../../android-tv/app/src/main/java/com/moontvplus/tv/CompanionClient.java"
	if out, err := exec.Command("javac", "-encoding", "UTF-8", "-cp", jar, "-d", dir, classes, "testdata/PairedTV.java").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	cat := fixtureCatalog(t)
	cat.Sources[0].Site.Headers = map[string]string{"Referer": "https://watch.example/", "User-Agent": "TV/1", "Cookie": "private", "Authorization": "private"}
	srv, err := Start(t.TempDir(), host+":0", cat)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "java", "-cp", dir+string(os.PathListSeparator)+jar, "com.moontvplus.tv.PairedTV", srv.Addr, srv.Fingerprint)
	cmd.Stdin = strings.NewReader(srv.NewCode() + "\n")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	if len(srv.Devices()) != 0 || len(cat.Watch.History()) != 1 || !cat.Watch.IsFavorite("a", "42") {
		t.Fatal("incomplete TV round trip")
	}
}

func TestPairedTVPlayback(t *testing.T) {
	cat := fixtureCatalog(t)
	srv, post := startTest(t, t.TempDir(), cat)
	pair := func() string {
		return pairToken(t, post("pair", "", map[string]string{"name": "tv", "code": srv.NewCode()}, 200))
	}
	token, other := pair(), pair()
	q := map[string]any{"site": "a", "id": "42", "keyword": "film", "page": 1}
	post("detail", token, q, 422)
	post("search", token, q, 200)
	b := post("detail", token, q, 200)
	var d struct{ Episodes []episode }
	if json.Unmarshal(b, &d) != nil || len(d.Episodes) != 1 || bytes.Contains(b, []byte("private-value")) {
		t.Fatalf("detail %s", b)
	}
	ep := d.Episodes[0]
	play := map[string]string{"site": "a", "flag": ep.Flag, "id": ep.ID}
	post("play", other, play, 422)
	if !strings.Contains(string(post("play", token, play, 200)), "https://video.example/file.mp4") {
		t.Fatal("media URL")
	}
	q["enabled"] = true
	for range 2 {
		post("favorite", token, q, 200)
	}
	q["episode"], q["position"], q["duration"] = ep.Name, 19, 120
	q["episodeID"] = "expired"
	post("progress", token, q, 422)
	q["episodeID"], q["quality"] = ep.ID, "SD"
	post("progress", token, q, 200)
	if got := cat.Watch.History()[0].Quality; got != "SD" {
		t.Fatal(got)
	}
	b = post("state", other, struct{}{}, 200)
	if len(cat.Watch.Favorites()) != 1 || !bytes.Contains(b, []byte(`"position":19`)) || bytes.Contains(b, []byte("private-value")) {
		t.Fatalf("state %s", b)
	}
	q["enabled"] = false
	post("favorite", other, q, 200)
	if len(cat.Watch.Favorites()) != 0 {
		t.Fatal("favorite remained")
	}
}

func TestDirectOnly(t *testing.T) {
	rows := directStreams([]byte(`{"data":{"url":["HD","https://cdn.example/a","https://cdn.example/b","https://cdn.example/a",{"name":"bad","header":{"Cookie":"x"},"url":"https://cdn.example/c"},{"name":"SD","url":"https://cdn.example/d"}]}}`))
	if len(rows) != 3 || rows[0].Name != "HD" || rows[1].Name != "" || rows[2].Name != "SD" {
		t.Fatal(rows)
	}
	for _, raw := range []string{"http://video.example", "https://a.local", "https://127.0.0.1", "https://example.com:444", "https://name@video.example", "https://video.example|header"} {
		if PublicURL(raw) {
			t.Error(raw)
		}
	}
	for _, raw := range []string{`{"url":"https://video.example","parse":"1"}`, `{"data":{"url":"https://video.example","jx":1}}`, `{"header":{"Cookie":"a"},"url":"https://video.example"}`} {
		if len(directStreams([]byte(raw))) != 0 {
			t.Error(raw)
		}
	}
}
