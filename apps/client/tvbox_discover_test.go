package main

import (
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

type fakeDiscoverSecrets map[string][]byte

func (f fakeDiscoverSecrets) Get(k string) ([]byte, error) {
	if v, ok := f[k]; ok {
		return v, nil
	}
	return nil, mygo.ErrSecretNotFound
}
func (f fakeDiscoverSecrets) Set(k string, b []byte, _ ...mygo.SecretOptions) error {
	f[k] = b
	return nil
}
func (f fakeDiscoverSecrets) Delete(k string) error { delete(f, k); return nil }

const discoverV3 = "0123456789abcdef0123456789abcdef"

func discoverHTTP(reply func(*http.Request) (int, string)) *http.Client {
	return &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		code, body := reply(r)
		res := updateResponse(code, body)
		res.Request = r
		return res, nil
	})}
}
func TestLocalDiscoverProvider(t *testing.T) {
	const v4 = "eyJtest.payload.example"
	hc := discoverHTTP(func(r *http.Request) (int, string) {
		q := r.URL.Query()
		switch r.URL.Host {
		case "api.themoviedb.org":
			if q.Get("api_key") != discoverV3 && r.Header.Get("Authorization") != "Bearer "+v4 {
				t.Error("missing credential")
			}
			switch r.URL.Path {
			case "/3/configuration":
				return 200, `{"images":{}}`
			case "/3/trending/movie/week":
				return 200, `{"page":1,"total_pages":3,"results":[{"id":9,"title":"长夜","vote_average":8.3,"poster_path":"/p.png","genre_ids":[9648]}]}`
			default:
				return 503, "bad"
			}
		case "movie.douban.com":
			if q.Get("type") != "tv" || q.Get("page_start") != "24" || q.Get("tag") != "韩剧" || q.Has("api_key") || r.Header.Get("Authorization") != "" {
				t.Error("wrong fallback request")
			}
			return 200, `{"subjects":[{"id":"1","title":"回家"}]}`
		}
		t.Error(r.URL.Host)
		return 403, ""
	})
	for _, key := range []string{discoverV3, v4} {
		if _, err := testDiscoverKey(t.Context(), hc, key); err != nil {
			t.Fatal(err)
		}
		reader := discoveryReader(hc)
		page, err := (discoverQuery{category: "movie_hot"}).fetch(t.Context(), reader, 1, key)
		if err != nil || page.fallback || !page.more || len(page.items) != 1 || page.items[0].Score != "8.3" || page.items[0].CoverURL != "https://image.tmdb.org/t/p/w500/p.png" {
			t.Fatal(page, err)
		}
		page, err = (discoverQuery{category: "tv_kr"}).fetch(t.Context(), reader, 2, key)
		if err != nil || !page.fallback || page.more || len(page.items) != 1 || page.items[0].Title != "回家" {
			t.Fatal(page, err)
		}
	}
	bad := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) { return nil, errors.New(r.URL.String()) })}
	if _, err := testDiscoverKey(t.Context(), bad, discoverV3); err == nil || strings.Contains(err.Error(), discoverV3) {
		t.Fatal("unsafe credential error")
	}
	for _, raw := range []string{"https://unrelated.example/3/test", "http://api.themoviedb.org/3/test", "https://movie.douban.com/j/search_subjects?api_key=test"} {
		req, _ := http.NewRequest("GET", raw, nil)
		if _, err := (discoverTransport{hc.Transport}).RoundTrip(req); err == nil {
			t.Fatal(raw)
		}
	}
}

func TestLocalDiscoverRank(t *testing.T) {
	st := tvbox.NewStore("")
	if err := st.SaveHistory(tvbox.HistoryEntry{Title: "星河"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.ToggleFavorite(tvbox.FavoriteEntry{Title: "长夜"}); err != nil {
		t.Fatal(err)
	}
	p := discoverPage{items: []tvbox.DiscoverItem{
		{ID: "1", Title: "星河"}, {ID: "2", Title: "橙子"}, {ID: "3", Title: "长夜"},
		{ID: "4", Title: "谜案", Genres: []string{"推理", "犯罪"}, CoverURL: "https://other.example/secret"},
	}}
	seen := map[string]bool{}
	p.prepare(st, []string{"悬疑烧脑"}, seen)
	if len(p.items) != 4 || p.items[0].Title != "谜案" || p.items[1].Title != "长夜" || p.items[3].Title != "星河" || p.items[2].Title != "橙子" {
		t.Fatal(p.items)
	}
	for _, it := range p.items {
		if it.CoverURL != "" {
			t.Fatal(it)
		}
	}
	next := discoverPage{items: p.items, more: true}
	next.prepare(nil, nil, seen)
	if next.more || len(next.items) > 0 {
		t.Fatal(next)
	}
}

func waitDiscovery(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !tt.HasText(label) {
		if time.Now().After(deadline) {
			t.Fatal(label, tt.Texts())
		}
		runtime.Gosched()
		tt.Advance(16 * time.Millisecond)
	}
}
func TestLocalDiscoverUI(t *testing.T) {
	for _, home := range []bool{false, true} {
		var queries atomic.Int32
		hc := discoverHTTP(func(r *http.Request) (int, string) {
			q := r.URL.Query()
			if q.Get("q") != "" {
				queries.Add(1)
				return 200, `[{"type":"movie","id":"7","title":"搭配"}]`
			}
			if q.Get("tag") == "综艺" {
				return 200, `{"subjects":[{"title":"下饭片单","id":5}]}`
			}
			if q.Get("type") == "tv" {
				return 200, `{"subjects":[{"title":"剧集片单","id":2}]}`
			}
			return 200, `{"subjects":[{"title":"电影片单","id":1}]}`
		})
		a := &app{}
		dir := t.TempDir()
		var picked string
		selected := ui.NewSignal(discoverQuery{category: "movie_hot"})
		tt := newTestUI(t, func() {
			ui.Column().Children(func() {
				m := vodManager{task: a.task(), profile: vodProfile{dir: dir, http: hc}}
				m.discoverFilters(selected)
				ui.Dynamic(func() {
					m.discoverResults(selected.Get(), home, fakeDiscoverSecrets{}, func(it tvbox.DiscoverItem, has bool) {
						if has {
							t.Error("unexpected subscription")
						}
						picked = it.Title
					})
				})
			})
		}, 430, 900)
		for _, step := range [][2]string{{"电影片单", "热门剧集"}, {"剧集片单", "下饭"}, {"下饭片单", "下饭片单"}, {"搭配", "下饭"}} {
			waitDiscovery(t, tt, step[0])
			if err := tt.Click(step[1]); err != nil {
				t.Fatal(err, tt.Texts())
			}
		}
		waitDiscovery(t, tt, "剧集片单")
		if picked != "下饭片单" || queries.Load() != int32(len(tvbox.ExpandMoodQuery("下饭"))) {
			t.Fatal(picked, queries.Load())
		}
		tt.Close()
	}
}

func TestLocalDiscoverSettingsUI(t *testing.T) {
	a := &app{}
	dir := t.TempDir()
	store := fakeDiscoverSecrets{}
	hc := discoverHTTP(func(r *http.Request) (int, string) {
		if r.URL.Query().Get("api_key") != discoverV3 {
			return 401, ""
		}
		return 200, `{"images":{}}`
	})
	if err := (discoverConfig{key: discoverV3}).save(store, dir); err != nil {
		t.Fatal(err)
	}
	other, err := loadDiscoverConfig(store, filepath.Join(dir, "other"))
	if err != nil || other.key != "" {
		t.Fatal("profiles not isolated")
	}
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			m := vodManager{task: a.task(), profile: vodProfile{dir: dir, http: hc}}
			m.discoverPreferences(store)
		})
	}, 390, 844)
	defer tt.Close()
	for _, step := range [][2]string{{"切换到豆瓣", "测试密钥"}, {"v3 API Key 验证通过", "切换到豆瓣"}, {"使用已存 TMDB 密钥", "使用已存 TMDB 密钥"}, {"已切换到TMDB", "清除密钥"}, {"确认", "确认"}} {
		waitDiscovery(t, tt, step[0])
		if err := tt.Click(step[1]); err != nil {
			t.Fatal(err, tt.Texts())
		}
	}
	waitDiscovery(t, tt, "密钥已清除，已使用豆瓣")
	if len(store) != 0 || a.vodNav.revision().Peek() != 3 {
		t.Fatal("failed to refresh")
	}
	if err := tt.Click("TMDB 密钥"); err != nil {
		t.Fatal(err)
	}
	tt.Type(discoverV3)
	if err := tt.Click("保存并使用 TMDB"); err != nil {
		t.Fatal(err)
	}
	waitDiscovery(t, tt, "已切换到TMDB")
	cfg, err := loadDiscoverConfig(store, dir)
	if err != nil || cfg.activeKey() != discoverV3 || a.vodNav.revision().Peek() != 4 {
		t.Fatal("validated key was not saved")
	}
}

func TestLocalDiscoverPagesUI(t *testing.T) {
	dir := t.TempDir()
	store := fakeDiscoverSecrets{}
	if err := (discoverConfig{key: discoverV3}).save(store, dir); err != nil {
		t.Fatal(err)
	}
	hc := discoverHTTP(func(r *http.Request) (int, string) {
		switch r.URL.Query().Get("page") {
		case "1":
			return 200, `{"page":1,"total_pages":2,"results":[{"id":7,"title":"第一部"}]}`
		case "2":
			return 200, `{"page":2,"total_pages":2,"results":[{"id":7,"title":"重复影片"},{"id":8,"title":"第二部"}]}`
		default:
			t.Error("unexpected page")
			return 400, ""
		}
	})
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			m := vodManager{task: (&app{}).task(), profile: vodProfile{dir: dir, http: hc}}
			m.discoverResults(discoverQuery{category: "movie_hot"}, false, store, func(tvbox.DiscoverItem, bool) {})
		})
	}, 520, 1080)
	defer tt.Close()
	waitDiscovery(t, tt, "第一部")
	if err := tt.Click("加载更多影片"); err != nil {
		t.Fatal(err, tt.Texts())
	}
	waitDiscovery(t, tt, "第二部")
	if !tt.HasText("第一部") || tt.HasText("重复影片") || tt.HasText("加载更多影片") {
		t.Fatal(tt.Texts())
	}
}

func TestLocalDiscoverPick(t *testing.T) {
	a := &app{router: ui.NewRouter("/tvbox-browse")}
	m := vodManager{task: mobileTask{a: a}, pendingPick: &vodPageEntry{query: "星河"}}
	if m.resumePick(&tvbox.State{}) {
		t.Fatal("no source")
	}
	st := tvbox.State{Subscriptions: []tvbox.Subscription{{ID: "a"}}}
	if !m.resumePick(&st) || m.resumePick(&st) || a.vodNav.find(a.router.Query("local")).query != "星河" {
		t.Fatal("pending search")
	}
	d := watchFilm()
	d.hit.item.TypeName = "电影"
	d.hit.item.Year = "2024"
	a.vodNav.rememberPick(tvbox.DiscoverItem{ID: "7", Source: "tmdb", Title: "星河", Year: "2023"})
	if _, ok := a.vodNav.discoverHint(d); !ok {
		t.Fatal("matching film")
	}
	d.hit.item.Year = "2000"
	if _, ok := a.vodNav.discoverHint(d); ok {
		t.Fatal("different year")
	}
}
