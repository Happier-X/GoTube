package tvbox

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"golang.org/x/text/encoding"
	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/encoding/unicode"
)

func TestSubtitleEncodings(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		codec      encoding.Encoding
	}{
		{"UTF16LE", "简体字幕 🌞", unicode.UTF16(unicode.LittleEndian, unicode.UseBOM)},
		{"UTF16BE", "繁體字幕 🌞", unicode.UTF16(unicode.BigEndian, unicode.UseBOM)},
		{"GBK", "简体字幕", simplifiedchinese.GBK},
		{"GB18030", "简体字幕 🌞", simplifiedchinese.GB18030},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := "1\r00:00:01,000 --> 00:00:02,000\r" + tc.body + "\r"
			encoded, err := tc.codec.NewEncoder().String(input)
			if err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "text/plain")
				_, _ = w.Write([]byte(encoded))
			}))
			defer srv.Close()
			rows, err := New(Config{}).FetchSubtitle(t.Context(), SubtitleTrack{URL: srv.URL + "/a.srt"}, nil)
			if err != nil || len(rows) != 1 || rows[0].Text != tc.body {
				t.Fatal(rows, err)
			}
		})
	}
}

func subtitleArchive(t *testing.T, name, body string) []byte {
	t.Helper()
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	entry, err := w.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = entry.Write([]byte(body)); err != nil {
		t.Fatal(err)
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestSubtitleContainerValidation(t *testing.T) {
	const line = "1\n00:00:01,000 --> 00:00:02,000\n字幕\n"
	maxBody := line + strings.Repeat(" ", MaxSubtitleBytes-len(line))
	if got := ParseSubtitle(subtitleArchive(t, "film/film.chs.srt", maxBody), ""); len(got) != 1 || got[0].Text != "字幕" {
		t.Fatal(got)
	}
	badCRC := subtitleArchive(t, "film.srt", maxBody)
	central := bytes.LastIndex(badCRC, []byte("PK\x01\x02"))
	badCRC[central+16] ^= 1
	for name, raw := range map[string][]byte{
		"extra":           []byte(maxBody + " "),
		"oversize":        subtitleArchive(t, "movie.srt", maxBody+" "),
		"CRC":             badCRC,
		"unsafe name":     subtitleArchive(t, "../movie.srt", line),
		"nested ZIP":      subtitleArchive(t, "movie.ass", string(subtitleArchive(t, "movie.srt", line))),
		"non subtitle":    subtitleArchive(t, "movie.txt", line),
		"broken ZIP":      []byte("PK\x03\x04\n" + line),
		"odd UTF-16":      []byte("\xff\xfe\x01"),
		"unpaired UTF-16": []byte("\xfe\xff\xd8\x00"),
		"truncated GB":    []byte(line + "\x81"),
		"binary":          []byte("\x00" + line),
		"bad UTF-8 BOM":   []byte("\xef\xbb\xbf" + line + "\xd6\xd0"),
	} {
		if text, _ := DecodeSubtitle(raw, "a.srt"); text != "" {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSubtitleMatchingZIP(t *testing.T) {
	var items []remoteItem
	for _, file := range []string{"Movie2.zip", "Archive.zip", "Movie.chs.ZIP", "movie.en.srt"} {
		items = append(items, remoteItem{RemoteEntry: RemoteEntry{Name: file}})
	}
	tracks := pickSubtitles("movie.mp4", items, func(it remoteItem) string { return it.Name })
	if len(tracks) != 2 || tracks[0].Lang != "chs" || tracks[1].Lang != "en" {
		t.Fatal(tracks)
	}
}
