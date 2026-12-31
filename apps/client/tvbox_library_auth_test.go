package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"

	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestLibraryOpenListAccount(t *testing.T) {
	for _, token := range []bool{false, true} {
		lib, _ := publicLibrary("https://lib.example/mount/", tvbox.RemoteOpenList)
		login := libraryLogin{User: "user", Password: "password"}
		if token {
			login = libraryLogin{Token: "static"}
		}
		page := libraryPage{lib: lib, dir: "/", pending: login}
		hc := newCMSHTTP()
		var logins int
		hc.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "lib.example" || r.Method != "POST" || r.Header.Get("Cookie") != "" {
				t.Fatal("out of scope")
			}
			body := `{"code":200,"data":{"content":[{"name":"Film.mp4"}]}}`
			status := 200
			if r.URL.Path == "/mount/api/auth/login" {
				var in struct{ Username, Password string }
				if token || r.Header.Get("Authorization") != "" || json.NewDecoder(r.Body).Decode(&in) != nil || in.Username != login.User || in.Password != login.Password {
					t.Fatal("login")
				}
				logins++
				if logins == 1 {
					body = `{"code":200,"data":{"token":"first"}}`
				} else {
					body = `{"code":200,"data":{"token":"reissued"}}`
				}
			} else {
				auth := r.Header.Get("Authorization")
				switch {
				case token && auth == "static":
				case !token && auth == "first":
					status = 401
				case !token && auth == "reissued":
				default:
					t.Fatal("missing token")
				}
				if r.URL.Path == "/mount/api/fs/get" {
					body = `{"code":200,"data":{"raw_url":"https://cdn.example/Film.mp4"}}`
				}
			}
			resp := updateResponse(status, body)
			resp.Request = r
			return resp, nil
		})
		if _, err := page.fetch(t.Context(), hc, ""); err != nil || len(page.items) != 1 || page.pending != (libraryLogin{}) {
			t.Fatal("browse", err)
		}
		page.keyword = "Film"
		if _, err := page.fetch(t.Context(), hc, ""); err != nil || len(page.items) != 1 {
			t.Fatal("search", err)
		}
		video, err := page.fetch(t.Context(), hc, page.items[0].Path)
		if err != nil || video.private == nil || video.media != "https://cdn.example/Film.mp4" || len(video.headers) != 0 {
			t.Fatal("play", err)
		}
		if !token && logins != 2 || token && logins != 0 {
			t.Fatal(logins)
		}
		next := video.private.mediaClient().Transport.(libraryScope)
		next.base = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
				t.Fatal("token forwarded to video host")
			}
			return updateResponse(200, "ok"), nil
		})
		req, _ := http.NewRequest("GET", video.media, nil)
		resp, err := next.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
}
func TestLibraryDAVScope(t *testing.T) {
	lib, _ := publicLibrary("https://dav.example/files", tvbox.RemoteWebDAV)
	login := libraryLogin{User: "name", Password: "pass"}
	page := libraryPage{lib: lib, pending: login, dir: "/"}
	hc := newCMSHTTP()
	calls := 0
	hc.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		u, p, ok := r.BasicAuth()
		if !ok || u != login.User || p != login.Password {
			t.Fatal("missing auth")
		}
		body := `<multistatus xmlns="DAV:"><response><href>/files/Movie.mp4</href></response><response><href>/files/Movie.srt</href></response></multistatus>`
		resp := updateResponse(207, body)
		resp.Request = r
		return resp, nil
	})
	if _, err := page.fetch(t.Context(), hc, ""); err != nil || len(page.items) != 1 {
		t.Fatal(err)
	}
	video, err := page.fetch(t.Context(), hc, "/Movie.mp4")
	if err != nil || len(video.tracks) != 1 || len(video.headers) > 0 || video.private == nil {
		t.Fatal(err)
	}
	tr := video.private.mediaClient().Transport.(libraryScope)
	tr.base = hc.Transport
	for _, raw := range []string{video.media, video.tracks[0].url} {
		req, _ := http.NewRequest("GET", raw, nil)
		resp, err := tr.RoundTrip(req)
		if err != nil || req.Header.Get("Authorization") != "" {
			t.Fatal("media", err)
		}
		resp.Body.Close()
	}
	before := calls
	for _, raw := range []string{"https://other.example/files/Movie.mp4", "https://dav.example/files-other/a", "https://dav.example/files/../a", "https://dav.example/files/%2e%2e/a", "https://dav.example/files/%252e%252e/a", "http://dav.example/files/a"} {
		req, _ := http.NewRequest("GET", raw, nil)
		if _, err := tr.RoundTrip(req); err == nil {
			t.Fatal("out of scope")
		}
	}
	if calls != before {
		t.Fatal("bad target reached network")
	}
	tr.base = updateRoundTrip(func(r *http.Request) (*http.Response, error) { return updateResponse(307, ""), nil })
	r, _ := http.NewRequest("GET", video.media, nil)
	if _, err := tr.RoundTrip(r); err == nil {
		t.Fatal("redirect")
	}
}

type noLibraryVault struct{ fakeDiscoverSecrets }

func (noLibraryVault) Set(string, []byte, ...mygo.SecretOptions) error { return errCMS }
func TestLibraryStorageAndSearch(t *testing.T) {
	dir := t.TempDir()
	search := tvbox.NewStore(filepath.Join(dir, "search"))
	vault := fakeDiscoverSecrets{}
	lib, _ := publicLibrary("https://example.org/lib", tvbox.RemoteOpenList)
	login := libraryLogin{User: "private-name", Password: "private-password"}
	p := libraryPage{lib: lib}
	if p.connect(newCMSHTTP(), login) != nil {
		t.Fatal("connect")
	}
	if _, err := saveLibrary(dir, noLibraryVault{vault}, lib, "home", p.access); !errors.Is(err, errLibrarySecret) || len(libraryStore(dir).LoadState().Libraries) > 0 {
		t.Fatal("saved without vault")
	}
	first, err := saveLibrary(dir, vault, lib, "home", p.access)
	if err != nil {
		t.Fatal(err)
	}
	p.access.login = libraryLogin{Token: "private-token"}
	second, err := saveLibrary(dir, vault, lib, "work", p.access)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID == second.ID || len(vault) != 2 || len(libraryStore(dir).LoadState().Libraries) != 2 || len(search.LoadState().Libraries) != 0 {
		t.Fatal("library identity or implicit search")
	}
	for _, saved := range []tvbox.RemoteLibrary{first, second} {
		if editSearchLibrary(search, saved, true) != nil {
			t.Fatal("join search")
		}
	}
	if len(search.LoadState().Libraries) != 2 {
		t.Fatal("second account at same URL lost")
	}
	if got, err := loadLibraryLogin(vault, dir, first); err != nil || got != login {
		t.Fatal("wrong account")
	}
	login.Password = "private-rotated"
	if err := renewLibraryLogin(vault, dir, first, login); err != nil {
		t.Fatal(err)
	}
	reopened := libraryPage{lib: first}
	if err := reopened.restore(dir, newCMSHTTP(), vault); err != nil || reopened.access.login != login {
		t.Fatal("credential rotation")
	}
	changed := first
	changed.BaseURL = "https://other.example"
	if _, e := loadLibraryLogin(vault, dir, changed); e == nil {
		t.Fatal("origin mismatch")
	}
	if _, e := loadLibraryLogin(vault, t.TempDir(), first); e == nil {
		t.Fatal("site/account mismatch")
	}
	if err := filepath.WalkDir(dir, func(file string, d fs.DirEntry, e error) error {
		if e != nil || d.IsDir() {
			return e
		}
		b, e := os.ReadFile(file)
		if bytes.Contains(b, []byte("private-")) {
			t.Fatal("plaintext credential in profile")
		}
		return e
	}); err != nil {
		t.Fatal(err)
	}
	if removeLibrary(dir, vault, search, first) != nil || len(vault) != 1 || len(libraryStore(dir).LoadState().Libraries) != 1 || !slices.EqualFunc(search.LoadState().Libraries, []tvbox.RemoteLibrary{second}, sameLibrary) {
		t.Fatal("remove")
	}
	if _, e := loadLibraryLogin(vault, dir, first); e == nil {
		t.Fatal("deleted account")
	}
	if renewLibraryLogin(vault, dir, first, login) == nil {
		t.Fatal("deleted account recreated")
	}
}
func TestLibraryLoginControls(t *testing.T) {
	a := &app{}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			task := a.task()
			task.feedback()
			libraryLoginControls(task, ui.NewSignal("https://media.example/dav"), func(libraryPage) { t.Fatal("empty credentials") })
		})
	}, 390, 844)
	defer tt.Close()
	if tt.Click("登录媒体库") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("登录 OpenList") || tt.Click("登录 WebDAV") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(100 * time.Millisecond)
	if !tt.HasText("请填写账号和密码，或只填写 OpenList Token") {
		t.Fatal(tt.Texts())
	}
}
