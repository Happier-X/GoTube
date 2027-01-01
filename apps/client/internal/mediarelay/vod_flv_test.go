package mediarelay

import (
	"bytes"
	"context"
	"encoding/binary"

	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testVODFLV(t *testing.T, data []byte, indexed bool) []byte {
	t.Helper()
	ranges := make(chan string, 8)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "test" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Error("missing playback headers")
		}
		ranges <- r.Header.Get("Range")
		http.ServeContent(w, r, "a.flv", time.Time{}, bytes.NewReader(data))
	}))
	defer s.Close()
	l := New(s.Client(), s.URL, map[string]string{"Referer": "test"}, func(raw string) bool { return raw == s.URL })
	life, cancel := context.WithCancel(t.Context())
	defer cancel()
	serve, err := l.OpenFLV(life)
	if err != nil {
		t.Fatal(err)
	}
	get := func(leaf string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		serve(w, httptest.NewRequest("GET", "/"+leaf, nil), leaf)
		return w
	}
	list := get("stream.m3u8").Body.String()
	if !strings.Contains(list, "#EXT-X-PLAYLIST-TYPE:VOD") || !strings.Contains(list, "\n1.ts\n") || !strings.HasSuffix(list, "#EXT-X-ENDLIST\n") {
		t.Fatal(list)
	}
	if get("../1.ts").Code != 404 || len(ranges) != 1 || <-ranges != "bytes=0-" {
		t.Fatal("unexpected probe")
	}
	w := get("1.ts")
	if w.Code != 200 || w.Body.Len() == 0 || w.Body.Len()%188 != 0 {
		t.Fatalf("segment %d, %d bytes", w.Code, w.Body.Len())
	}
	if len(ranges) != 1 {
		t.Fatal("missing seek request")
	}
	span, ok := parseRelayRange(<-ranges)
	if !ok || span.first <= 0 || span.last < span.first || data[span.first] != 9 {
		t.Fatal(span)
	}
	if indexed {
		off := int(binary.BigEndian.Uint32(data[5:9])) + 4
		n := int(binary.BigEndian.Uint32(data[off:]) & 0xffffff)
		m := parseVODFLVMeta(data[off+11 : off+11+n])
		p := vodFLVPlan{total: int64(len(data)), life: life}
		// Only supply the prefix through the first GOP. Scanning to EOF cannot succeed.
		e := p.index(bytes.NewReader(data[:span.first]))

		if len(m.positions) < 2 || e != nil || p.keys[1].pos != span.first || p.keys[2].pos != span.last+1 {
			t.Fatalf("metadata not used: %+v, span %v", m, span)
		}
	}
	cancel()
	if get("0.ts").Code != 410 {
		t.Fatal("expired route")
	}
	return w.Body.Bytes()
}

func TestVODFLVScan(t *testing.T) {
	testVODFLV(t, flvTestInput(flvTestFrame(0, true), flvTestFrame(4000, true), flvTestFrame(4040, false)), false)
}

func TestVODFLVFFmpeg(t *testing.T) {
	ff := os.Getenv("GOTUBE_TEST_FFMPEG")
	if ff == "" {
		t.Skip("set GOTUBE_TEST_FFMPEG to FFmpeg with libopenh264 and libkvazaar")
	}
	for _, codec := range []string{"libopenh264", "libkvazaar"} {
		t.Run(codec, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sample.flv")
			cmd := exec.CommandContext(t.Context(), ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=128x96:rate=10", "-f", "lavfi", "-i", "anullsrc=r=44100:cl=stereo", "-t", "9", "-c:v", codec, "-g", "20", "-threads", "2", "-c:a", "aac", "-flvflags", "add_keyframe_index", path)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			ts := testVODFLV(t, data, true)
			cmd = exec.CommandContext(t.Context(), ff, "-v", "error", "-xerror", "-i", "pipe:0", "-map", "0:v", "-map", "0:a", "-f", "null", "-")
			cmd.Stdin = bytes.NewReader(ts)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, out)
			}
		})
	}
}
