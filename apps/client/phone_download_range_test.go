package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func movieRangeFetch(t *testing.T, playlist string, segment func(*http.Request) *http.Response) movieFetch {
	t.Helper()
	client := &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.Header.Get("User-Agent") != "TestPlayer" || req.Header.Get("Cookie") != "" || req.Header.Get("Authorization") != "" {
			t.Fatal(req.Header)
		}
		var resp *http.Response
		if req.URL.Path == "/index.m3u8" {
			if req.Header.Get("Range") != "" {
				t.Fatal("range on playlist")
			}
			resp = updateResponse(200, playlist)
		} else {
			if req.Header.Get("Accept-Encoding") != "identity" {
				t.Fatal("missing identity encoding")
			}
			resp = segment(req)
		}
		resp.Request = req
		return resp, nil
	})}
	return vodMediaFetcher(client, "https://site.example", map[string]string{"User-Agent": "TestPlayer", "Cookie": "secret", "Authorization": "secret"})
}

func TestMovieRangeTS(t *testing.T) {
	const list = "#EXTM3U\n#EXTINF:1,\n#EXT-X-BYTERANGE:376@100\nfile.ts?sig=private\n#EXTINF:2,\n#EXT-X-BYTERANGE:376\n./file.ts?sig=private\n#EXT-X-ENDLIST"
	ts := make([]byte, 376)
	ts[0], ts[188] = 0x47, 0x47
	calls := 0
	fetch := movieRangeFetch(t, list, func(r *http.Request) *http.Response {
		want := []string{"100-475", "476-851"}[calls]
		if r.Header.Get("Range") != "bytes="+want || r.URL.RawQuery != "sig=private" {
			t.Fatal(r.Header, r.URL)
		}
		calls++
		resp := updateResponse(206, string(ts))
		resp.Header.Set("Content-Range", "bytes "+want+"/852")
		return resp
	})
	movie := (vodCursor{watchFilm(), 0, 0}).offlineMovie()
	dir := t.TempDir()
	var progress int64
	if err := movie.save(t.Context(), dir, "https://cdn.example/index.m3u8", fetch, func(n int64) { progress = n }); err != nil {
		t.Fatal(err)
	}
	rows := phoneMovies(dir)
	if len(rows) != 1 || progress != 752 || calls != 2 {
		t.Fatal(rows, progress, calls)
	}
	local, err := rows[0].localPlaylist()
	if err != nil || !strings.Contains(local, "376@0\nstream") || !strings.Contains(local, "376@376\nstream") {
		t.Fatal(local, err)
	}
	b, err := os.ReadFile(filepath.Join(dir, movie.key()+".json"))
	if err != nil || bytes.Contains(b, []byte("private")) {
		t.Fatal(err, string(b))
	}
}

func movieTestBox(kind, data string) string {
	return string(binary.BigEndian.AppendUint32(nil, uint32(len(data)+8))) + kind + data
}

func TestMovieRangeFragmentedMP4(t *testing.T) {
	box := movieTestBox
	init := box("ftyp", "iso6abcd") + box("moov", "metadata")
	fragment := box("styp", "msdh") + box("moof", "fragment") + box("mdat", "frames")
	list := fmt.Sprintf(`#EXTM3U
#EXT-X-MAP:URI="movie.mp4?a=1,2",BYTERANGE="%d@0"
#EXTINF:2,
#EXT-X-BYTERANGE:%d@%d
movie.mp4?a=1,2
#EXTINF:2,
#EXT-X-BYTERANGE:%d
movie.mp4?a=1,2
#EXT-X-ENDLIST`, len(init), len(fragment), len(init), len(fragment))
	offset := 0
	fetch := movieRangeFetch(t, list, func(req *http.Request) *http.Response {
		body := fragment
		if offset == 0 {
			body = init
		}
		want := fmt.Sprintf("%d-%d", offset, offset+len(body)-1)
		if req.URL.RawQuery != "a=1,2" || req.Header.Get("Range") != "bytes="+want {
			t.Fatal(req.URL, req.Header)
		}
		offset += len(body)
		resp := updateResponse(206, body)
		resp.ContentLength = -1
		resp.Header.Set("Content-Range", "bytes "+want+"/*")
		return resp
	})
	var out bytes.Buffer
	var vod vodOfflineInfo
	n, err := writeMovie(t.Context(), "https://cdn.example/index.m3u8", fetch, &out, func(int64) {}, &vod)
	if err != nil || out.String() != init+fragment+fragment || n != int64(offset) || len(vod.Parts) != 0 || vod.MKV {
		t.Fatal(err, n, offset, vod)
	}
	for _, bad := range []string{init, fragment[:len(fragment)-1], box("moof", "fragment"), box("mdat", "frames"), "not media"} {
		if _, err := copyMovieBoxes(io.Discard, strings.NewReader(bad), int64(len(bad)), false); err == nil {
			t.Error("accepted invalid fragment")
		}
	}
}

const standaloneMovieList = `#EXTM3U
#EXT-X-VERSION:7
#EXT-X-MAP:URI="video/init.mp4?sig=a,b"
#EXTINF:2,
video/1.m4s
#EXTINF:1.5,
video/2.m4s
#EXT-X-ENDLIST`

func TestMovieStandaloneFragmentedMP4(t *testing.T) {
	box := movieTestBox
	init := box("ftyp", "iso6abcd") + box("moov", "metadata")
	first := box("styp", "msdh") + box("moof", "first") + box("mdat", "frames")
	last := box("sidx", "index") + box("moof", "last") + box("mdat", "frames")
	want := init + first + last
	calls := 0
	fetch := movieRangeFetch(t, standaloneMovieList, func(req *http.Request) *http.Response {
		calls++
		if req.Header.Get("Range") != "" {
			t.Fatal("unexpected range on whole object", req.Header)
		}
		switch req.URL.RequestURI() {
		case "/video/init.mp4?sig=a,b":
			return updateResponse(http.StatusOK, init)
		case "/video/1.m4s":
			r := updateResponse(http.StatusOK, first)
			r.ContentLength = -1
			return r
		case "/video/2.m4s":
			return updateResponse(http.StatusOK, last)
		default:
			t.Fatal(req.URL)
			return nil
		}
	})
	dir := t.TempDir()
	movie := (vodCursor{watchFilm(), 0, 0}).offlineMovie()
	var progress int64
	if err := movie.save(t.Context(), dir, "https://cdn.example/index.m3u8", fetch, func(n int64) { progress = n }); err != nil {
		t.Fatal(err)
	}
	rows := phoneMovies(dir)
	if calls != 3 || len(rows) != 1 || rows[0].Size != int64(len(want)) || progress != rows[0].Size ||
		rows[0].VOD == nil || rows[0].VOD.MKV || len(rows[0].VOD.Parts) != 0 {
		t.Fatal(calls, rows, progress)
	}
	// Android opens the merged file. Windows serves the same bytes as MP4
	// over a local range-capable relay, with no TS playlist.
	file := rows[0].key() + ".media"
	data, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil || string(data) != want || !mediaHeader(data) {
		t.Fatal("invalid offline MP4", err)
	}
	raw, err := serveLocalVideo(t.Context(), dir, file, "video/mp4", "", rows[0].Size)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), "GET", raw, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-", len(init)+len(first)))
	client := localVideoClient()
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err = io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 206 || resp.Header.Get("Content-Type") != "video/mp4" || string(data) != last {
		t.Fatal(err, resp.Status, resp.Header, len(data))
	}
}

func TestMovieStandaloneRejectResponse(t *testing.T) {
	box := movieTestBox
	init := box("ftyp", "iso6abcd") + box("moov", "metadata")
	part := box("moof", "fragment") + box("mdat", "frames")
	for _, tc := range []struct {
		body, name, value string
		status            int
		length            int64
	}{
		{part, "", "", 206, -1},
		{part, "Content-Range", "bytes 0-9/50", 200, -1},
		{part, "Content-Encoding", "gzip", 200, -1},
		{part, "", "", 200, int64(len(part) + 1)},
		{part + "X", "", "", 200, int64(len(part))},
		{part + "X", "", "", 200, -1},
		{part[:len(part)-1], "", "", 200, -1},
		{init, "", "", 200, -1},
		{"not a media segment", "", "", 200, -1},
	} {
		fetch := movieRangeFetch(t, standaloneMovieList, func(req *http.Request) *http.Response {
			if req.URL.Path == "/video/init.mp4" {
				return updateResponse(200, init)
			}
			resp := updateResponse(tc.status, tc.body)
			resp.ContentLength = tc.length
			if tc.name != "" {
				resp.Header.Set(tc.name, tc.value)
			}
			return resp
		})
		dir := t.TempDir()
		movie := (vodCursor{watchFilm(), 0, 0}).offlineMovie()
		if err := movie.save(t.Context(), dir, "https://cdn.example/index.m3u8", fetch, func(int64) {}); err == nil {
			t.Fatal(tc)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatal("partial files", files, err)
		}
	}
}

func TestMovieRangeRejectPlaylist(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/index.m3u8")
	const media = "#EXTINF:1,\n#EXT-X-BYTERANGE:376@0\nx"
	const init = "#EXT-X-MAP:URI=\"init.mp4\"\n"
	const whole = "#EXTINF:1,\n1.m4s\n"
	for _, line := range []string{
		init + media,
		init + whole + media,
		init + whole + "#EXT-X-DISCONTINUITY\n" + whole,
		init + whole + init + whole,
		init + "#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n" + whole,
		"#EXT-X-MAP:URI=\"init.mp4\",BYTERANGE=\"24@0\"\n" + whole,
		"#EXT-X-MAP:URI=\"init.mp4\",BYTERANGE=\"\"\n" + whole,
		"#EXT-X-BYTERANGE:376\nx",
		"#EXT-X-BYTERANGE:0@0\nx",
		"#EXT-X-BYTERANGE:376@-1\nx",
		"#EXT-X-BYTERANGE:376@9223372036854775807\nx",
		"#EXT-X-BYTERANGE:376@9223372036854775300\nx\n#EXT-X-BYTERANGE:376\nx",
		"#EXT-X-BYTERANGE:376@0\n#EXT-X-BYTERANGE:376@0\nx",
		media + "\n#EXT-X-BYTERANGE:376\ny",
		media + "\nx\n#EXT-X-BYTERANGE:376\nx",
		media + "\n#EXT-X-BYTERANGE:376",
		"#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n" + media,
		"#EXT-X-MAP:URI=\"http://host.example/file\",BYTERANGE=\"24@0\"\n" + media,
		"#EXT-X-MAP:URI=\"x\",BYTERANGE=\"24\"\n" + media,
		"#EXT-X-MAP:URI=\"x\",URI=\"y\",BYTERANGE=\"24@0\"\n" + media,
		"#EXT-X-MAP:URI=\"x\",BYTERANGE=\"24@0\"\n" + media + "\n#EXT-X-DISCONTINUITY\n" + media,
	} {
		if _, err := parseMoviePlaylist(base, strings.NewReader("#EXTM3U\n"+line+"\n#EXT-X-ENDLIST")); err == nil {
			t.Error(line)
		}
	}
}

func TestMovieRangeRejectResponse(t *testing.T) {
	const list = "#EXTM3U\n#EXTINF:1,\n#EXT-X-BYTERANGE:564@0\nfile.ts\n#EXT-X-ENDLIST"
	ts := make([]byte, 564)
	ts[0], ts[188], ts[376] = 0x47, 0x47, 0x47
	for _, tc := range []struct {
		status            int
		content, encoding string
		length            int64
		delta             int
	}{
		{200, "bytes 0-563/564", "", 564, 0},
		{206, "", "", 564, 0},
		{206, "bytes 1-564/565", "", 564, 0},
		{206, "bytes 0-563/563", "", 564, 0},
		{206, "bytes 0-563/564", "gzip", 564, 0},
		{206, "bytes 0-563/564", "", 565, 0},
		{206, "bytes 0-563/564", "", -1, -188},
		{206, "bytes 0-563/564", "", -1, 1},
	} {
		fetch := movieRangeFetch(t, list, func(*http.Request) *http.Response {
			resp := updateResponse(tc.status, string(append(bytes.Clone(ts), 0)[:len(ts)+tc.delta]))
			resp.ContentLength = tc.length
			resp.Header.Set("Content-Range", tc.content)
			if tc.encoding != "" {
				resp.Header.Set("Content-Encoding", tc.encoding)
			}
			return resp
		})
		dir := t.TempDir()
		movie := (vodCursor{watchFilm(), 0, 0}).offlineMovie()
		if err := movie.save(t.Context(), dir, "https://cdn.example/index.m3u8", fetch, func(int64) {}); err == nil {
			t.Fatal(tc)
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatal("partial files", files, err)
		}
	}
}
