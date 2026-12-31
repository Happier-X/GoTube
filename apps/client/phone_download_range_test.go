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

func TestMovieRangeFragmentedMP4(t *testing.T) {
	box := func(kind, data string) string {
		return string(binary.BigEndian.AppendUint32(nil, uint32(len(data)+8))) + kind + data
	}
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

func TestMovieRangeRejectPlaylist(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/index.m3u8")
	const media = "#EXTINF:1,\n#EXT-X-BYTERANGE:376@0\nx"
	for _, line := range []string{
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
