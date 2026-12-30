package main

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPhoneDownloadFilteredTVBox(t *testing.T) {
	const original = "https://cdn.example.com/hls/index.m3u8?ticket=a%2Bb"
	const local = "http://127.0.0.1:45341/m/filtered-download.m3u8"
	const route = "/api/tvbox/play?key=tvbox%3Atest&sourceId=7&episodeIndex=0"
	c := newAPIClient("https://site.example", "session")
	c.playbackSettings = &deviceStore{dir: t.TempDir()}
	d := searchResult{Source: "test", ID: "7", Episodes: []string{route}}
	saved := mediaRelayWrap
	t.Cleanup(func() { mediaRelayWrap = saved })
	mediaRelayWrap = func(ctx context.Context, u string, headers map[string]string, filter bool) (string, error) {
		if u != original || !filter || len(headers) != 0 {
			t.Fatal("unexpected relay", u, filter, headers)
		}
		return local, nil
	}
	c.http.Transport = updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/tvbox/play" || req.URL.Query().Get("adblock") != "true" {
			t.Fatal("unexpected site request", req.URL)
		}
		return updateResponse(200, `{"url":"`+original+`"}`), nil
	})
	raw, err := c.phoneDownloadURL(t.Context(), d, 0)
	if err != nil || d.Episodes[0] != route {
		t.Fatal("download changed playback detail", err, d.Episodes)
	}
	if siteDownloadable(local) {
		t.Error("offered a phone-only relay for server download")
	}
	d.Episodes[0] = local
	if err := c.queueEpisode(t.Context(), d, 0); err == nil {
		t.Fatal("queued a loopback URL on the site")
	}
	d.ProxyMode = true
	if got, err := c.phoneDownloadURL(t.Context(), d, 0); err != nil || got != local {
		t.Fatal("forced proxy unwrapped", got, err)
	}
	d.ProxyMode = false
	if got, err := c.phoneDownloadURL(t.Context(), d, 0); err != nil || got != original {
		t.Fatal("lost original for a previously resolved episode", got, err)
	}
	if c.playableVOD(t.Context(), &d, 0) != local {
		t.Fatal("download changed filtered online playback")
	}
	part := make([]byte, 376)
	part[0], part[188] = 0x47, 0x47
	fetch := func(ctx context.Context, u string) (*http.Response, error) {
		data := part
		switch u {
		case local:
			data = []byte("#EXTM3U\n#EXTINF:2,\n" + local + "?u=segment&tag=example\n#EXT-X-ENDLIST")
		case original:
			data = []byte("#EXTM3U\n#EXTINF:2,\nclip.ts?sig=a%2Bb\n#EXT-X-ENDLIST")
		case "https://cdn.example.com/hls/clip.ts?sig=a%2Bb":
		default:
			t.Fatal("unexpected media request", u)
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", u, nil)
		return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
	var dst bytes.Buffer
	if _, err := writePhoneMovie(t.Context(), raw, fetch, &dst, func(int64) {}); err != nil || !bytes.Equal(dst.Bytes(), part) {
		t.Fatal("offline HLS failed with ad filtering enabled", err, dst.Len())
	}
	m := phoneMovie{ID: d.ID, Source: d.Source}
	dir := t.TempDir()
	if err := m.save(t.Context(), dir, raw, fetch, func(int64) {}); err != nil {
		t.Fatal(err)
	}
	movies := phoneMovies(dir)
	b, err := os.ReadFile(filepath.Join(dir, m.key()+".media"))
	if err != nil || len(movies) != 1 || movies[0].Size != int64(len(part)) || !bytes.Equal(part, b) {
		t.Fatal("saved segment mismatch", err, len(movies), len(b))
	}
}

func TestPhoneDownloadRelayBoundaries(t *testing.T) {
	c := newAPIClient("https://site.example", "session")
	c.playbackSettings = &deviceStore{dir: t.TempDir()}
	saved := mediaRelayWrap
	t.Cleanup(func() { mediaRelayWrap = saved })
	const local = "http://127.0.0.1:45341/m/"
	mediaRelayWrap = func(ctx context.Context, u string, headers map[string]string, filter bool) (string, error) {
		if len(headers) > 0 {
			return local + "headers.m3u8", nil
		}
		return local + "http.m3u8", nil
	}
	for _, raw := range []string{"https://cdn.example.com/v.m3u8@Referer=https://watch.example/", "http://cdn.example.com/v.m3u8"} {
		relay, err := c.preparePlayableMedia(t.Context(), raw, nil)
		if err != nil || !registeredRelay(relay) {
			t.Fatal(err, relay)
		}
		d := searchResult{Episodes: []string{relay}}
		if got, err := c.phoneDownloadURL(t.Context(), d, 0); err != nil || got != relay {
			t.Fatal("unwrapped header-bound or HTTP media", err, got)
		}
		for _, index := range []int{-1, 1} {
			if _, err := c.phoneDownloadURL(t.Context(), d, index); err == nil {
				t.Fatal("missing episode accepted")
			}
		}
	}
	previous := previewLANHTTP
	previewLANHTTP = "1"
	t.Cleanup(func() { previewLANHTTP = previous })
	for _, raw := range []string{local + "expired.m3u8", local + "http.m3u8?extra=1", "https://[::1]/test.m3u8", "https://localhost/test.m3u8"} {
		if siteDownloadable(raw) {
			t.Error("phone-only address offered to site", raw)
		}
	}
}

func TestPhoneMovieStorage(t *testing.T) {
	root := t.TempDir()
	m := phoneMovie{Source: "test", ID: "2", Episode: 0, Title: "电影"}
	ts := make([]byte, 188*2)
	ts[0] = 71
	ts[188] = 71
	fetch := func(ctx context.Context, raw string) (*http.Response, error) {
		req, _ := http.NewRequest("GET", raw, nil)
		data := ts
		switch raw {
		case "https://cdn.example/master":
			data = []byte("#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=100\nvideo/stream")
		case "https://cdn.example/video/stream":
			data = []byte("#EXTM3U\n#EXTINF:2,\nfirst.ts?a=3\n/second.ts\n#EXT-X-ENDLIST")
		case "https://cdn.example/video/first.ts?a=3", "https://cdn.example/second.ts":
		default:
			t.Fatal(raw)
		}
		return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
	err := m.save(t.Context(), root, "https://cdn.example/master", fetch, func(int64) {})
	movies := phoneMovies(root)
	if err != nil || len(movies) != 1 || movies[0].Size != 752 {
		t.Fatal(err, movies)
	}
	stat, _ := os.Stat(filepath.Join(root, m.key()+".media"))
	if stat == nil || stat.Size() != 752 {
		t.Fatal(stat)
	}
	if err := m.save(t.Context(), root, "https://cdn.example/master", fetch, func(int64) {}); err == nil {
		t.Fatal("overwrote existing file")
	}
	m.Episode = 1
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := m.save(ctx, root, "https://cdn.example/master", fetch, func(int64) {}); err == nil {
		t.Fatal("ignored cancellation")
	}
	if entries, _ := os.ReadDir(root); len(entries) != 2 {
		t.Fatal(entries)
	}
}
func TestPhonePlaylistTracks(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/master.m3u8")
	paired := "#EXT-X-STREAM-INF:BANDWIDTH=4000000, AUDIO = \"main\"\nhigh.m3u8\n"
	audio := "#EXT-X-MEDIA:GROUP-ID=\"main\",TYPE=AUDIO,URI=\"sound.m3u8\"\n"
	for _, body := range []string{paired + audio, audio + paired, strings.Replace(paired, "AUDIO", "VIDEO", 1)} {
		if got, err := parseMoviePlaylist(base, strings.NewReader("#EXTM3U\n"+body)); err == nil {
			t.Errorf("would download an incomplete rendition: %s", got.variant)
		}
	}
	mixed := "#EXTM3U\n" + audio + paired + "#EXT-X-STREAM-INF:BANDWIDTH=1000000\nstandalone.m3u8"
	got, err := parseMoviePlaylist(base, strings.NewReader(mixed))
	if err != nil || got.variant != "https://cdn.example/path/standalone.m3u8" {
		t.Error("did not choose self-contained rendition", got.variant, err)
	}
	const unsafe = "#EXT-X-STREAM-INF:BANDWIDTH=999999\nhttp://cdn.example/plain.m3u8\n"
	const safe = "#EXT-X-STREAM-INF:BANDWIDTH=3000000\nstandalone.m3u8\n"
	for _, body := range []string{safe + unsafe, unsafe + safe} {
		got, err := parseMoviePlaylist(base, strings.NewReader("#EXTM3U\n"+body))
		if err != nil || got.variant != "https://cdn.example/path/standalone.m3u8" {
			t.Errorf("unusable sibling blocked HTTPS download: %q %v", got.variant, err)
		}
	}
	if _, err := parseMoviePlaylist(base, strings.NewReader("#EXTM3U\n"+unsafe)); err == nil {
		t.Fatal("accepted an HTTP variant")
	}
	if _, err := parseMoviePlaylist(base, strings.NewReader("#EXTM3U\n"+audio+"clip.ts\n#EXT-X-ENDLIST")); err == nil {
		t.Fatal("treated a master missing its variant declaration as a complete movie")
	}
}

func TestPhonePlaylistTruncatedGroup(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/master.m3u8")
	const prefix = "#EXTM3U\n#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"main\",NAME=\"Original\"\n#EXT-X-STREAM-INF:BANDWIDTH=1000000,AUDIO=\"main\"\nvideo.m3u8\n"
	long := strings.Repeat("#"+strings.Repeat("x", 1022)+"\n", 4096)
	const external = "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"main\",NAME=\"Dub\",URI=\"audio.m3u8\""
	if got, err := parseMoviePlaylist(base, strings.NewReader(prefix+long+external)); err == nil {
		t.Fatal("made track decision from a partial playlist", got.variant)
	}
}

func TestPhonePlaylistPaddedTags(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/master.m3u8")
	const media = "#EXTM3U\n#EXT-X-MEDIA-SEQUENCE \t: 257\n#EXT-X-KEY : METHOD=AES-128,URI=\"key?sig=x:y%2Bz\"\n#EXTINF\t: 2.5,title\none.ts?sig=a:b\n#EXT-X-KEY\t: METHOD=NONE\n#EXTINF:1,\ntwo.ts\n#EXT-X-ENDLIST"
	got, err := parseMoviePlaylist(base, strings.NewReader(media))
	if err != nil || len(got.parts) != 2 {
		t.Fatal(got, err)
	}
	first := got.parts[0]
	if first.key != "https://cdn.example/path/key?sig=x:y%2Bz" || first.raw != "https://cdn.example/path/one.ts?sig=a:b" ||
		binary.BigEndian.Uint64(first.iv[8:]) != 257 || first.ticks != tsClockHz*5/2 || got.parts[1].key != "" {
		t.Errorf("lost segment metadata: %+v", got.parts)
	}
	for _, tag := range []string{"#EXT-X-MAP : URI=\"init.mp4\"", "#EXT-X-BYTERANGE\t:188@0", "#EXT-X-KEY :METHOD=SAMPLE-AES", "#EXT-X-MEDIA-SEQUENCE :invalid"} {
		if _, err := parseMoviePlaylist(base, strings.NewReader("#EXTM3U\n"+tag+"\n#EXTINF:2,\none.ts\n#EXT-X-ENDLIST")); err == nil {
			t.Errorf("ignored unsupported or invalid tag %s", tag)
		}
	}
}

func TestPhonePlaylistClearDeclaration(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/master.m3u8")
	const prefix = "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"k.key\"\n#EXTINF:2,\none.ts\n#EXT-X-KEY:"
	const suffix = "\n#EXTINF:2,\ntwo.ts\n#EXT-X-ENDLIST"
	for _, declaration := range []string{"METHOD=NONE", " METHOD = NONE", "\tMETHOD\t=\tNONE "} {
		playlist, err := parseMoviePlaylist(base, strings.NewReader(prefix+declaration+suffix))
		if err != nil || len(playlist.parts) != 2 || playlist.parts[0].key != "https://cdn.example/path/k.key" || playlist.parts[1].key != "" {
			t.Errorf("clear transition %q: %v", declaration, err)
		}
	}
	for _, bad := range []string{" METHOD = NONE,URI=\"unexpected\"", "METHOD=NONE,METHOD=NONE", "METHOD=NO NE", "METHOD=NONE,", "METHOD=NONE=NONE"} {
		if _, err := parseMoviePlaylist(base, strings.NewReader(prefix+bad+suffix)); err == nil {
			t.Errorf("invalid declaration accepted: %q", bad)
		}
	}
}

func TestPhoneDownloadIncompletePlaylists(t *testing.T) {
	const master = "https://cdn.example/media.m3u8"
	for _, tag := range []string{
		"#EXT-X-SKIP:SKIPPED-SEGMENTS=3",
		"#EXT-X-SKIP \t: SKIPPED-SEGMENTS=1",
		"#EXT-X-SKIP:SKIPPED-SEGMENTS=bad",
		"#EXT-X-GAP", "#EXT-X-I-FRAMES-ONLY",
	} {
		calls := 0
		fetch := func(ctx context.Context, raw string) (*http.Response, error) {
			calls++
			data := make([]byte, 376)
			data[0], data[188] = 0x47, 0x47
			if raw == master {
				data = []byte("#EXTM3U\n" + tag + "\n#EXTINF:2,\npart.ts\n#EXT-X-ENDLIST")
			}
			req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
			return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
		}
		var dst bytes.Buffer
		_, err := writePhoneMovie(t.Context(), master, fetch, &dst, func(int64) {})
		if err == nil || calls != 1 || dst.Len() != 0 {
			t.Errorf("%s: requests=%d saved=%d err=%v", tag, calls, dst.Len(), err)
		}
	}
	base, _ := url.Parse(master)
	const full = "#EXTM3U\n#EXT-X-SKIP:SKIPPED-SEGMENTS=0\n#EXTINF:2,\npart.ts\n#EXT-X-ENDLIST"
	if got, err := parseMoviePlaylist(base, strings.NewReader(full)); err != nil || len(got.parts) != 1 {
		t.Fatal("zero skipped segments", got, err)
	}
}

func TestPhonePlaylistDownloadBOM(t *testing.T) {
	const base = "https://cdn.example/path/"
	part := make([]byte, 376)
	part[0], part[188] = 0x47, 0x47
	fetch := func(ctx context.Context, raw string) (*http.Response, error) {
		data := part
		switch raw {
		case base + "master":
			data = []byte("\ufeff#EXTM3U\r\n#EXT-X-STREAM-INF:BANDWIDTH=2000000\r\nmedia")
		case base + "media":
			data = []byte("\ufeff#EXTM3U\n#EXTINF:2,\npart.ts\n#EXT-X-ENDLIST")
		case base + "part.ts":
		default:
			t.Fatal("unexpected download URL", raw)
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
		return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
	}
	var dst bytes.Buffer
	if _, err := writePhoneMovie(t.Context(), base+"master", fetch, &dst, func(int64) {}); err != nil || !bytes.Equal(dst.Bytes(), part) {
		t.Fatal("BOM download failed", err, dst.Len())
	}
}

func TestPhonePlaylistIsolation(t *testing.T) {
	u, _ := url.Parse("https://site.example/hls")
	for _, bad := range []string{"#EXT-X-KEY:METHOD=SAMPLE-AES,URI=\"key\"\na.ts\n#EXT-X-ENDLIST", "http://cdn.example/x.ts\n#EXT-X-ENDLIST", "live.ts", "file:///x\n#EXT-X-ENDLIST", "#EXT-X-MAP:URI=\"init\"\nfile.ts\n#EXT-X-ENDLIST"} {
		if _, err := parseMoviePlaylist(u, strings.NewReader("#EXTM3U\n"+bad)); err == nil {
			t.Fatal(bad)
		}
	}
	v := phoneMovie{Source: "cms", ID: "x", Episode: 1, Server: true}
	site := "https://site.example"
	raw := v.serverURL(site)
	if _, err := v.serverPart(site, raw); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(raw, "site.", "other.", 1), strings.Replace(raw, "cms", "other", 1), strings.Replace(raw, "playlist.m3u8", "../file", 1), strings.Replace(raw, "local?", "abc?", 1)} {
		if _, err := v.serverPart(site, bad); err == nil {
			t.Fatal(bad)
		}
	}
}
func TestPhonePlaylistKeySpacing(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/show.m3u8")
	for _, line := range []string{
		"METHOD = AES-128 , URI = \"key?sig=a%2Bb,c=d\" , IV = 0x1a , KEYFORMAT = \"identity\"",
		" URI\t=\t\"key?sig=a%2Bb,c=d\"\t,\tIV=0x1a, METHOD=AES-128\t",
	} {
		key, err := parsePlaylistKey(base, line)
		if err != nil || key.raw != "https://cdn.example/path/key?sig=a%2Bb,c=d" || !key.explicit || key.iv[15] != 26 {
			t.Errorf("lost key attributes %q: %+v %v", line, key, err)
		}
	}
	for _, line := range []string{
		"METHOD=AES-128,URI=\"key", "METHOD=AES-128,URI=\"key\"junk", "METHOD=AES-128,URI=\"key\",",
		"METHOD=AES-128,URI=\"key\",KEYFORMAT=\"\"", "METHOD=AES-128,URI=\"key\", KEYFORMAT = \"other\"",
		"METHOD = AES-128, URI = \"key\", URI = \"other\"", "METHOD = AES-128, URI = \"http://cdn.example/key\"",
		"METHOD = AES-128, URI = \"https://user@cdn.example/key\"", "METHOD = AES-128, URI = \"key\", IV = 0xzz",
	} {
		if _, err := parsePlaylistKey(base, line); err == nil {
			t.Errorf("accepted invalid key %q", line)
		}
	}
}

func TestPlaylistIdentityKey(t *testing.T) {
	base, _ := url.Parse("https://site.example/f/playlist.m3u8")
	data := `#EXTM3U
#EXT-X-MEDIA-SEQUENCE:23
#EXT-X-KEY:METHOD=AES-128,URI="key?a=1,2"
seg.ts
#EXT-X-KEY:METHOD=AES-128,URI="second",IV=0x1a
next.ts
#EXT-X-KEY:METHOD=NONE
last.ts
#EXT-X-ENDLIST`
	v, err := parseMoviePlaylist(base, strings.NewReader(data))
	if err != nil || len(v.parts) != 3 {
		t.Fatal(v, err)
	}
	a, b, c := v.parts[0], v.parts[1], v.parts[2]
	if a.key != "https://site.example/f/key?a=1,2" || binary.BigEndian.Uint64(a.iv[8:]) != 23 || b.iv[15] != 26 || c.key != "" {
		t.Fatal(v)
	}
	key := []byte("0123456789abcdef")
	block, _ := aes.NewCipher(key)
	ts := make([]byte, 376)
	ts[0] = 0x47
	ts[188] = 0x47
	encrypted := append(bytes.Clone(ts), bytes.Repeat([]byte{8}, 8)...)
	cipher.NewCBCEncrypter(block, a.iv[:]).CryptBlocks(encrypted, encrypted)
	reader := partReader{block: block}
	var dst bytes.Buffer
	if _, err := reader.copyPart(&dst, bytes.NewReader(encrypted), a); err != nil || !bytes.Equal(ts, dst.Bytes()) {
		t.Fatal("segment mismatch", err)
	}
	for _, bad := range []string{`METHOD=AES-128,URI="http://test/key"`, `METHOD=AES-128,URI="key",KEYFORMAT="other"`, `METHOD=AES-128,URI="key",IV=0xzz`} {
		if _, err := parsePlaylistKey(base, bad); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestOfflinePlaybackReplay(t *testing.T) {
	last := videoState{Ready: true, DurationMS: 60000, PositionMS: 60000, Ended: true}
	tick := platformVideoState{Ready: true, Playing: true, Position: time.Second, Duration: time.Minute}
	if !acceptOfflineProgress(last, tick, false, false) {
		t.Fatal("replay blocked by previous completion")
	}
	last.Ended = false
	last.PositionMS = 30000
	if acceptOfflineProgress(last, tick, false, false) || !acceptOfflineProgress(last, tick, false, true) {
		t.Fatal("only a confirmed seek may rewind active progress")
	}
	tick.Position = 55 * time.Second
	if acceptOfflineProgress(last, tick, true, false) || !acceptOfflineProgress(last, tick, false, false) {
		t.Fatal("preview position saved or forward playback ignored")
	}
}

func TestOfflinePlaybackFallbackCheckpoints(t *testing.T) {
	dir := t.TempDir()
	m := phoneMovie{ID: "tail", Source: "local", Size: 1}
	data, _ := json.Marshal(m)
	for ext, b := range map[string][]byte{".json": data, ".media": {1}} {
		if err := os.WriteFile(filepath.Join(dir, m.key()+ext), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const duration = 19960 * time.Millisecond
	const target = 18800 * time.Millisecond
	var guard offlineTailSeek
	last := videoState{Ready: true, Checkpoint: true, PositionMS: target.Milliseconds(), DurationMS: duration.Milliseconds()}
	save := m.checkpoint(dir)
	save(last)
	check := func(want int64) {
		t.Helper()
		items := phoneMovies(dir)
		if len(items) != 1 || items[0].Resume != want {
			t.Fatalf("reopened %v, want %d seconds", items, want)
		}
	}
	check(18)
	next := target
	for range 3 {
		var ok bool
		next, ok = guard.fallback(next, duration)
		if !ok {
			t.Fatal("expected earlier keyframe")
		}
		for _, pos := range []time.Duration{next, 0, next + 120*time.Millisecond} {
			cur := platformVideoState{Ready: true, Playing: true, Position: pos, Duration: duration}
			if accepted, _ := guard.progress(last, cur, false, pos == next); accepted {
				t.Fatal("saved fallback", pos)
			}
			save(last) // Pause or leave before the requested frame.
			check(18)
		}
	}
	// Even if the previous checkpoint was later, a genuine user rewind
	// must commit once playback passes the original target.
	last.PositionMS = 19500
	save(last)
	check(19)
	landed := platformVideoState{Ready: true, Playing: true, Position: target + time.Millisecond, Duration: duration}
	if accepted, _ := guard.progress(last, landed, true, false); accepted {
		t.Fatal("saved preview")
	}
	accepted, commit := guard.progress(last, landed, false, false)
	if !accepted || !commit {
		t.Fatal("lost rewind")
	}
	last.PositionMS = landed.Position.Milliseconds()
	last.Checkpoint = commit
	save(last)
	check(18)
	if _, commit := guard.progress(last, landed, false, false); commit {
		t.Fatal("repeated checkpoint")
	}
	// On reopening, the resume point exists only on disk until the first
	// real frame. Leaving during recovery must not replace it with zero.
	reopened := phoneMovies(dir)[0]
	save = reopened.checkpoint(dir)
	resume, _ := reopened.playback().recovery.initialSeek(reopened.Resume, 0, duration)
	last = videoState{}
	firstRetry, ok := guard.fallback(resume, duration)
	if !ok || resume != 18*time.Second {
		t.Fatal("missing saved seek", resume)
	}
	if accepted, _ := guard.progress(last, platformVideoState{Ready: true, Playing: true, Position: firstRetry, Duration: duration}, false, true); accepted {
		t.Fatal("resume replaced by fallback")
	}
	last.Checkpoint = true
	save(last)
	check(18)
	end := platformVideoState{Ready: true, Ended: true, Duration: duration}
	if accepted, commit := guard.progress(last, end, false, false); !accepted || !commit {
		t.Fatal("lost real completion")
	}
	last = videoState{Ready: true, Ended: true, Checkpoint: true, DurationMS: duration.Milliseconds()}
	save(last)
	check(0)
	if accepted, _ := guard.progress(last, platformVideoState{Ready: true, Playing: true, Position: time.Second}, false, false); !accepted {
		t.Fatal("retry state leaked into replay")
	}
}

func TestPhoneMovieCheckpoints(t *testing.T) {
	dir := t.TempDir()
	m := phoneMovie{ID: "1", Source: "test", Size: 1}
	data, _ := json.Marshal(m)
	for ext, b := range map[string][]byte{".json": data, ".media": {1}} {
		if err := os.WriteFile(filepath.Join(dir, m.key()+ext), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	save := m.checkpoint(dir)
	save(videoState{Ready: true, PositionMS: 25299, DurationMS: 60000})
	save(videoState{Checkpoint: true})
	if got := phoneMovies(dir)[0].Resume; got != 25 {
		t.Fatal(got)
	}
	// Reopen the movie. The decoder may report zero before it has resumed.
	save = phoneMovies(dir)[0].checkpoint(dir)
	save(videoState{Ready: true, DurationMS: 60000})
	if got := phoneMovies(dir)[0].Resume; got != 25 {
		t.Fatal("startup tick erased offline resume", got)
	}
	save(videoState{Ready: true, PositionMS: 2000, DurationMS: 60000})
	if got := phoneMovies(dir)[0].Resume; got != 25 {
		t.Fatal("stale tick rewound offline resume", got)
	}
	save(videoState{Ready: true, PositionMS: -1, DurationMS: 60000, Checkpoint: true})
	if got := phoneMovies(dir)[0].Resume; got != 25 {
		t.Fatal("invalid position erased offline resume", got)
	}
	save(videoState{Ready: true, PositionMS: 21400, DurationMS: 60000, Checkpoint: true})
	if got := phoneMovies(dir)[0].Resume; got != 21 {
		t.Fatal(got)
	}
	save(videoState{Ready: true, Checkpoint: true, DurationMS: 60000})
	if got := phoneMovies(dir)[0].Resume; got != 0 {
		t.Fatal("explicit restart ignored", got)
	}
	save(videoState{Ready: true, PositionMS: 35000, DurationMS: 60000})
	save(videoState{Ready: true, Ended: true, DurationMS: 60000})
	if got := phoneMovies(dir)[0].Resume; got != 0 {
		t.Fatal(got)
	}
}

func TestPhoneMovieCheckpointRetry(t *testing.T) {
	dir := t.TempDir()
	m := phoneMovie{ID: "retry", Source: "test"}
	save := m.checkpoint(dir)
	path := filepath.Join(dir, m.key()+".position")
	// A directory in the way simulates a failed write on Windows and Android.
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	v := videoState{Ready: true, Checkpoint: true, PositionMS: 27000, DurationMS: 60000}
	save(v)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	save(v)
	if b, err := os.ReadFile(path); err != nil || string(b) != "27" {
		t.Fatal("checkpoint not retried after write failure", string(b), err)
	}
	backup := path + ".saved"
	if err := os.Rename(path, backup); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	block := filepath.Join(path, "busy")
	if err := os.WriteFile(block, nil, 0600); err != nil {
		t.Fatal(err)
	}
	v.Ended = true
	save(v)
	if err := os.Remove(block); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(backup, path); err != nil {
		t.Fatal(err)
	}
	save(v)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("completion not retried after removal failure", err)
	}
}

func TestQueueSiteEpisodes(t *testing.T) {
	c := newAPIClient("https://demo.example", "")
	d := searchResult{Source: "test", ID: "1", Title: "电影", Episodes: []string{"https://cdn.example/a.mp4", "https://cdn.example/a.M3U8"}}
	sent := 0
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		var v struct {
			EpisodeIndex   int
			M3U8URL, Title string
			Metadata       struct{ TotalEpisodes int }
		}
		if r.Method != "POST" || r.URL.Path != offlinePath || json.NewDecoder(r.Body).Decode(&v) != nil || v.EpisodeIndex != 1 || v.M3U8URL != d.Episodes[1] || v.Title != "电影_第2集" || v.Metadata.TotalEpisodes != 2 {
			t.Fatal(v)
		}
		sent++
		body := `{"task":{"id":"test"}}`
		if sent > 1 {
			body = `{}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	for _, i := range []int{-1, 0, 2} {
		if c.queueEpisode(t.Context(), d, i) == nil {
			t.Fatal(i)
		}
	}
	if err := c.queueEpisode(t.Context(), d, 1); err != nil {
		t.Fatal(err)
	}
	if c.queueEpisode(t.Context(), d, 1) == nil || sent != 2 {
		t.Fatal("accepted missing task ID")
	}
}
