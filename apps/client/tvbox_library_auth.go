// Adapted from MyDouyin ce63a428cf4f internal/tvbox/remote.go. See internal/mytv/NOTICE.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// Only this private session knows the login. Navigation, joint search results
// and both store files carry sanitized library references.
type libraryLogin struct{ User, Password, Token string }
type libraryAccess struct {
	login  libraryLogin
	origin string
	kind   tvbox.RemoteKind
	reader *tvbox.Client
}

var errLibrarySecret = errors.New("无法读取媒体库登录信息，请重新连接")

func (l libraryLogin) valid(kind tvbox.RemoteKind) bool {
	if strings.ContainsAny(l.User+l.Password+l.Token, "\r\n\x00") {
		return false
	}
	if l.Token != "" {
		return kind == tvbox.RemoteOpenList && l.User == "" && l.Password == ""
	}
	return (kind == tvbox.RemoteOpenList || kind == tvbox.RemoteWebDAV && !strings.Contains(l.User, ":")) && l.User != "" && l.Password != ""
}
func libraryPath(p string) bool {
	if p == "" || p == "/" {
		return true
	}
	return strings.HasPrefix(p, "/") && !strings.ContainsAny(p, "%\\\r\n\x00") && path.Clean(p) == strings.TrimSuffix(p, "/")
}
func cleanLibraryRef(l tvbox.RemoteLibrary) (tvbox.RemoteLibrary, error) {
	clean, err := publicLibrary(l.BaseURL, l.Kind)
	if err != nil || l.Kind == livePlaylist {
		return tvbox.RemoteLibrary{}, errCMS
	}
	if managedLibrary(l) {
		clean.ID = l.ID
		clean.Name = firstNonempty(truncateRunes(normalizeSearchQuery(l.Name), 50), clean.Name)
	}
	return clean, nil
}
func privateLibrary(l tvbox.RemoteLibrary) bool { return strings.HasPrefix(l.ID, "auth-") }
func managedLibrary(l tvbox.RemoteLibrary) bool {
	return privateLibrary(l) || strings.HasPrefix(l.ID, "saved-")
}
func sameLibrary(a, b tvbox.RemoteLibrary) bool {
	if privateLibrary(a) || privateLibrary(b) {
		if a.ID != b.ID {
			return false
		}
	}
	return a.Kind == b.Kind && a.BaseURL == b.BaseURL
}
func librarySecret(dir string, lib tvbox.RemoteLibrary) string {
	return "tvbox-library-" + phoneKey(filepath.Base(dir), lib.ID, lib.Kind, lib.BaseURL)
}
func libraryStore(dir string) *tvbox.Store { return tvbox.NewStore(filepath.Join(dir, "libraries")) }
func loadLibraryLogin(vault discoverSecrets, dir string, lib tvbox.RemoteLibrary) (libraryLogin, error) {
	if !privateLibrary(lib) || dir == "" {
		return libraryLogin{}, errLibrarySecret
	}
	for _, row := range libraryStore(dir).LoadState().Libraries {
		if !sameLibrary(lib, row) {
			continue
		}
		b, err := vault.Get(librarySecret(dir, lib))
		var v libraryLogin
		if err != nil || json.Unmarshal(b, &v) != nil || !v.valid(lib.Kind) {
			return libraryLogin{}, errLibrarySecret
		}
		return v, nil
	}
	return libraryLogin{}, errLibrarySecret
}
func (p *libraryPage) connect(hc *http.Client, login libraryLogin) error {
	clean, err := cleanLibraryRef(p.lib)
	if err != nil || !login.valid(clean.Kind) {
		return errCMS
	}
	origin, err := url.Parse(clean.BaseURL)
	if err != nil || !libraryPath(origin.Path) {
		return errCMS
	}
	c := *hc
	c.Jar = nil
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.Transport = libraryScope{base: hc.Transport, root: origin, kind: clean.Kind}
	p.access = &libraryAccess{login: login, origin: clean.BaseURL, kind: clean.Kind, reader: tvbox.NewLibraryReader(&c)}
	return nil
}
func (p *libraryPage) restore(dir string, hc *http.Client, vault discoverSecrets) error {
	if p.access != nil || !privateLibrary(p.lib) {
		return nil
	}
	login, err := loadLibraryLogin(vault, dir, p.lib)
	if err != nil {
		return err
	}
	return p.connect(hc, login)
}

// Catalog credentials are accepted only on the selected HTTPS base and the
// corresponding protocol's methods. Never replay login bodies on redirects.
type libraryScope struct {
	base  http.RoundTripper
	root  *url.URL
	kind  tvbox.RemoteKind
	media bool
	login libraryLogin
}

func (s libraryScope) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL
	if !cmsMediaURL(u.String()) || r.Host != u.Host || r.Response != nil || r.Header.Get("Cookie") != "" || u.Fragment != "" {
		return nil, errCMS
	}
	local := u.Host == s.root.Host && libraryPath(u.Path) && strings.HasPrefix(u.Path, s.root.Path+"/")
	if s.media {
		if (r.Method != "GET" && r.Method != "HEAD") || r.Header.Get("Authorization") != "" {
			return nil, errCMS
		}
		if s.kind == tvbox.RemoteWebDAV {
			if !local || u.RawQuery != "" || u.ForceQuery {
				return nil, errCMS
			}
			r = r.Clone(r.Context())
			r.SetBasicAuth(s.login.User, s.login.Password)
		}
	} else {
		if !local || u.RawQuery != "" || u.ForceQuery {
			return nil, errCMS
		}
		switch s.kind {
		case tvbox.RemoteWebDAV:
			if r.Method != "PROPFIND" || r.Header.Get("Depth") != "1" {
				return nil, errCMS
			}
		case tvbox.RemoteOpenList:
			if r.Method != "POST" {
				return nil, errCMS
			}
			switch strings.TrimPrefix(u.Path, s.root.Path) {
			case "/api/auth/login", "/api/fs/list", "/api/fs/get", "/api/fs/search":
			default:
				return nil, errCMS
			}
		default:
			return nil, errCMS
		}
	}
	resp, err := s.base.RoundTrip(r)
	if err == nil && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		return nil, errCMS
	}
	return resp, err
}
func (a *libraryAccess) mediaClient() *http.Client {
	c := newCMSHTTP()
	origin, _ := url.Parse(a.origin)
	c.Transport.(*http.Transport).ResponseHeaderTimeout = 12 * time.Second
	c.Transport = libraryScope{base: c.Transport, kind: a.kind, root: origin, media: true, login: a.login}
	return c
}
func (s libraryScope) CloseIdleConnections() {
	if c, ok := s.base.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
func (a *app) playPrivateLibrary(video *libraryPlayback, prefs settings, chrome androidPlayback) {
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	hc := video.private.mediaClient()
	hc.Timeout = 0
	relay, err := openLiveRelay(life, hc, video.media, nil)
	if err != nil {
		hc.CloseIdleConnections()
		ui.Text("无法建立媒体库播放连接").Style(dangerStyle)
		return
	}
	a.playResolvedMedia(relay, 0, prefs, false, nil, chrome, func(videoState) {})
}
func (a *app) privateLibraryTracks(video *libraryPlayback, chrome androidPlayback) {
	a.libraryTracks(chrome, nil)
	if len(video.tracks) == 0 {
		return
	}
	t := a.task()
	t.feedback()
	for _, track := range video.tracks {
		ui.Button("媒体库字幕 · " + track.label).Style(touchStyle).Disabled(t.busy).OnClick(func() {
			t.busy.Set(true)
			t.status.Set("")
			ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
			a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
				hc := video.private.mediaClient()
				defer hc.CloseIdleConnections()
				rows := readTVSubtitles(ctx, hc, track)
				return func() {
					t.busy.Set(false)
					if len(rows) == 0 {
						t.status.Set("字幕加载失败")
						return
					}
					chrome.subtitles.Set(rows)
					chrome.subtitleDelay.Set(0)
				}
			})
		})
	}
}
func storeLibraryLogin(vault discoverSecrets, dir string, lib tvbox.RemoteLibrary, login libraryLogin) error {
	if !privateLibrary(lib) || !login.valid(lib.Kind) {
		return errLibrarySecret
	}
	b, err := json.Marshal(login)
	if err != nil {
		return err
	}
	return vault.Set(librarySecret(dir, lib), b, mygo.SecretOptions{ThisDeviceOnly: true})
}
