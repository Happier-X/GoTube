package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func offlineFixture(t *testing.T, respond func(*http.Request) string) vodProfile {
	t.Helper()
	p := testVOD(t, respond)
	p.api = &apiClient{base: "https://site.example"}
	return p
}
func TestVODOfflineHLS(t *testing.T) {
	ts := make([]byte, 376)
	ts[0], ts[188] = 71, 71
	p := offlineFixture(t, func(r *http.Request) string {
		if r.Header.Get("User-Agent") != "TestPlayer" {
			t.Error(r.Header)
		}
		switch r.URL.Path {
		case "/1.mp4":
			return "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=100\nlist.m3u8"
		case "/list.m3u8":
			return "#EXTM3U\n#EXTINF:3.25,\na.ts?sig=private\n#EXTINF:2,\nb.ts\n#EXT-X-ENDLIST"
		case "/a.ts", "/b.ts":
			return string(ts)
		default:
			t.Fatal(r.URL)
			return ""
		}
	})
	c := vodCursor{watchFilm(), 0, 0}
	c.film.hit.source.page.site.Headers = map[string]string{"User-Agent": "TestPlayer", "Cookie": "private", "Authorization": "private"}
	j := vodDownload{cursor: c, movie: c.offlineMovie()}
	dir := filepath.Join(p.dir, "downloads")
	if err := j.save(t.Context(), p, dir, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	movies := phoneMovies(dir)
	if len(movies) != 1 || movies[0].Size != 752 {
		t.Fatal(movies)
	}
	movie := movies[0]
	data, err := os.ReadFile(filepath.Join(dir, movie.key()+".json"))
	if err != nil || strings.Contains(string(data), "private") || strings.Contains(string(data), "https:") || strings.Contains(string(data), "TestPlayer") {
		t.Fatal(string(data), err)
	}
	movie.checkpoint(dir)(videoState{Ready: true, PositionMS: 24000, DurationMS: 50000, Checkpoint: true})
	if phoneMovies(dir)[0].Resume != 24 {
		t.Fatal("checkpoint not restored")
	}
	list, err := movie.localPlaylist()
	if err != nil || !strings.Contains(list, "#EXT-X-TARGETDURATION:4") || !strings.Contains(list, "376@376\nstream") || strings.Contains(list, "https:") {
		t.Fatal(list, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	url, err := serveLocalVideo(ctx, dir, movie.key()+".media", "video/mp2t", list, movie.Size)
	if err != nil {
		t.Fatal(err)
	}
	client := localVideoClient()
	defer client.CloseIdleConnections()
	resp, err := client.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	data, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(data) != list {
		t.Fatal(resp.Status, err)
	}
	req, _ := http.NewRequest("GET", strings.TrimSuffix(url, ".m3u8"), nil)
	req.Header.Set("Range", "bytes=376-751")
	resp, err = client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	data, err = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 206 || err != nil || string(data) != string(ts) {
		t.Fatal(resp.Status, err)
	}
	movie.VOD.Parts[1].Size++
	if _, err = movie.localPlaylist(); err == nil {
		t.Fatal("accepted invalid ranges")
	}
}
func TestVODOfflineRefusesUnsafeMedia(t *testing.T) {
	for _, list := range []string{
		"#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n#EXTINF:3,\npart.ts",
		"#EXTINF:3,\nhttps://127.0.0.1/a.ts",
		"#EXTINF:3,\nhttp://cdn.example/a.ts",
		"#EXTINF:3,\nhttps://user:pass@cdn.example/a.ts",
	} {
		calls := 0
		p := offlineFixture(t, func(*http.Request) string { calls++; return "#EXTM3U\n" + list + "\n#EXT-X-ENDLIST" })
		c := vodCursor{watchFilm(), 0, 0}
		j := vodDownload{cursor: c, movie: c.offlineMovie()}
		err := j.save(t.Context(), p, p.dir, func(int64) {})
		files, _ := os.ReadDir(p.dir)
		if err == nil || calls != 1 || len(files) != 0 {
			t.Fatal(err, calls, files)
		}
	}
}
func TestVODDownloadQueue(t *testing.T) {
	var requests []string
	fail := true
	p := offlineFixture(t, func(r *http.Request) string {
		requests = append(requests, r.URL.Path)
		if fail && r.URL.Path == "/1.mp4" {
			return "invalid"
		}
		return "0000ftypisomtest"
	})
	posts := make(chan func(), 20)
	q := (&app{}).downloadsFor(p)
	defer q.close()
	q.post = func(f func()) { posts <- f }
	drain := func() {
		t.Helper()
		timer := time.NewTimer(4 * time.Second)
		defer timer.Stop()
		for len(q.jobs) > 0 {
			active := false
			for _, j := range q.jobs {
				active = active || j.cancel != nil
			}
			if !active {
				return
			}
			select {
			case f := <-posts:
				f()
			case <-timer.C:
				t.Fatal("queue stalled")
			}
		}
	}
	c := vodCursor{watchFilm(), 0, 0}
	if q.enqueue(c, 3, "") != 3 || q.enqueue(c, 3, "") != 0 {
		t.Fatal("duplicate batch")
	}
	q.remove(q.jobs[1])
	drain()
	if len(q.jobs) != 1 || q.jobs[0].issue == "" || strings.Join(requests, ",") != "/1.mp4,/3.mp4" {
		t.Fatal(requests, q.jobs)
	}
	fail = false
	q.jobs[0].issue = ""
	q.pump()
	drain()
	if len(q.jobs) != 0 || len(phoneMovies(q.dir)) != 2 || q.enqueue(c, 1, "") != 0 {
		t.Fatal("retry or saved check")
	}
	key := c.offlineMovie().key()
	c.film.detail.Routes[0].Episodes[0].URL = "https://cdn.example/1.mp4?sig=changed"
	if key != c.offlineMovie().key() {
		t.Fatal("expired URL broke identity")
	}
	c.route = 1
	if key == c.offlineMovie().key() {
		t.Fatal("route collision")
	}
	c.route = 0
	c.film.hit.source.sel.sub.ID = "other"
	if key == c.offlineMovie().key() {
		t.Fatal("subscription collision")
	}
}
func TestVODQueueCancel(t *testing.T) {
	for _, logout := range []bool{false, true} {
		started, done := make(chan struct{}), make(chan struct{})
		p := offlineFixture(t, func(r *http.Request) string { close(started); <-r.Context().Done(); return "invalid" })
		q := (&app{}).downloadsFor(p)
		posts := make(chan func(), 3)
		q.post = func(f func()) { posts <- f; close(done) }
		q.enqueue(vodCursor{watchFilm(), 0, 0}, 1, "")
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("not started")
		}
		if logout {
			q.close()
		} else {
			q.remove(q.jobs[0])
		}
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Fatal("worker did not stop")
		}
		(<-posts)()
		files, _ := os.ReadDir(q.dir)
		if len(files) != 0 || len(q.jobs) != 0 {
			t.Fatal(files, q.jobs)
		}
	}
}
func TestVODStageHandoff(t *testing.T) {
	p := offlineFixture(t, func(*http.Request) string { t.Fatal("unexpected background lookup"); return "" })
	c := vodCursor{watchFilm(), 0, 1}
	stage := p.stageVOD(t.Context(), c, "")
	if stage == nil || stage.video.media != c.episode().URL || stage.session.auto {
		t.Fatal(stage)
	}
	a := &app{api: p.api, preloadWifi: ui.NewSignal(true)}
	prepared := &preparedEpisode{client: p.api, index: 1, media: stage.video.media, player: &platformPlayer{}, expires: time.Now().Add(time.Minute), state: platformVideoState{Ready: true, Duration: time.Minute}, vod: stage}
	stopped := false
	prepared.stop = func() { stopped = true }
	b := &episodeBuffer{target: 1, staged: ui.NewSignal(prepared)}
	other := c
	other.route = 1
	if b.takeVOD(a, other) != nil {
		t.Fatal("wrong route")
	}
	a.preloadWifi.Set(false)
	if b.takeVOD(a, c) != nil {
		t.Fatal("metered handoff")
	}
	a.preloadWifi.Set(true)
	prepared.state.Playing = true
	if b.takeVOD(a, c) != nil {
		t.Fatal("already playing")
	}
	prepared.state.Playing = false
	if b.takeVOD(a, c) != prepared || !stopped || b.staged.Peek() != nil || b.takeVOD(a, c) != nil {
		t.Fatal("failed handoff")
	}
	session := stage.activate(tvbox.State{}, true)
	if !session.auto || session.current.flag != "主线" || session.resolver == nil || len(session.lines) != 1 || session.lines[0].flag != "备用" {
		t.Fatal(session)
	}
	c.film.hit.source.page.site.Type = tvbox.SiteSpider
	if p.stageVOD(t.Context(), c, "") != nil {
		t.Fatal("reused plugin grant")
	}
}
func TestVODSkipRuleScope(t *testing.T) {
	dir := t.TempDir()
	m := vodManager{watch: tvbox.NewStore(dir)}
	ref := watchFilm().bookmark()
	global := settings{IntroSeconds: 7, OutroSeconds: 15}
	for _, bad := range []string{"-1", "601", "3.1", ""} {
		if _, err := vodSkipRule("0", bad); err == nil {
			t.Fatal(bad)
		}
	}
	rule, err := vodSkipRule(" 60 ", "0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.watch.SetSkipRule(ref.SiteKey, ref.VodID, rule); err != nil {
		t.Fatal(err)
	}
	m.watch = tvbox.NewStore(dir)
	if got := m.skipSettings(global, ref.SiteKey, ref.VodID); got.IntroSeconds != 60 || got.OutroSeconds != 0 {
		t.Fatal(got)
	}
	if m.skipSettings(global, "other", ref.VodID).IntroSeconds != 7 {
		t.Fatal("scope")
	}
	if _, err = m.watch.SetSkipRule(ref.SiteKey, ref.VodID, tvbox.SkipRule{}); err != nil || m.skipSettings(global, ref.SiteKey, ref.VodID).OutroSeconds != 15 {
		t.Fatal(err)
	}
}

func TestVODSkipAndBatchUI(t *testing.T) {
	d := watchFilm()
	m := vodManager{watch: tvbox.NewStore(""), revision: ui.NewSignal(0), task: mobileTask{busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	p := &vodPlaybackSkip{last: videoState{Ready: true, PositionMS: 90045, DurationMS: 120350}, seconds: 30}
	if value, ok := p.mark(false); !ok || value != "90" {
		t.Fatal(value)
	}
	if value, ok := p.mark(true); !ok || value != "30" {
		t.Fatal(value)
	}
	if p.outro(0, time.Minute*2) != 0 {
		t.Fatal("skipped final episode")
	}
	p.hasNext = true
	if p.outro(0, time.Minute) != 0 || p.outro(0, time.Minute*2) != 30*time.Second {
		t.Fatal("short episode guard")
	}
	route, show := ui.NewSignal(0), ui.NewSignal(false)
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			m.skipButtons(d.bookmark(), settings{}, p)
			m.downloadButtons(d, route, func() { show.Set(true) })
		})
	}, 430, 1200)
	defer tt.Close()
	if tt.Click("跳过片头 0 秒 · 片尾 0 秒") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	if tt.Click("以当前进度设为片头") != nil || tt.Click("以剩余时间设为片尾") != nil || !tt.HasText("保存本片规则") {
		t.Fatal(tt.Texts())
	}
	if tt.Click("批量缓存") != nil {
		t.Fatal(tt.Texts())
	}
	tt.Advance(time.Second)
	route.Set(1)
	tt.Advance(time.Second)
	if !tt.HasText("备用 · 共 3 项，按下方列表顺序缓存，每批最多 100 项") || !tt.HasText("加入下载队列") || tt.Click(vodDownloads) != nil || !show.Peek() {
		t.Fatal(tt.Texts())
	}
}

func TestVODOfflineSuccessor(t *testing.T) {
	p := offlineFixture(t, func(*http.Request) string { return "0000ftypisomtest" })
	q := (&app{}).downloadsFor(p)
	defer q.close()
	posts := make(chan func(), 10)
	q.post = func(f func()) { posts <- f }
	c := vodCursor{watchFilm(), 0, 0}
	if q.enqueue(c, 3, "") != 3 {
		t.Fatal("batch")
	}
	for len(q.jobs) > 0 {
		select {
		case f := <-posts:
			f()
		case <-time.After(3 * time.Second):
			t.Fatal("timeout")
		}
	}
	movies := phoneMovies(q.dir)
	if len(movies) != 3 {
		t.Fatal(movies)
	}
	for _, m := range movies {
		c.index = m.Episode
		next, ok := c.step(1)
		if ok && m.VOD.Next != next.offlineMovie().key() || !ok && m.VOD.Next != "" {
			t.Fatal(m)
		}
	}
}
