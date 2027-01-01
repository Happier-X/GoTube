package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWindowsVODFLVLoopback(t *testing.T) {
	ff := os.Getenv("GOTUBE_TEST_FFMPEG")
	if ff == "" {
		t.Skip("set GOTUBE_TEST_FFMPEG to FFmpeg with libopenh264")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(args ...string) {
		t.Helper()
		if out, err := exec.CommandContext(ctx, ff, append([]string{"-v", "error", "-xerror"}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	file := filepath.Join(t.TempDir(), "movie.flv")
	run("-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-t", "10", "-c:v", "libopenh264", "-g", "50", "-c:a", "aac", "-flvflags", "add_keyframe_index", file)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := fixtureVODRelay(t, "movie.FLV", data)
	if !strings.HasSuffix(root, "/stream.m3u8") {
		t.Fatal("missing playlist")
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Get(root)
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	list := string(b)
	if err != nil || resp.StatusCode != 200 || !strings.Contains(list, "#EXT-X-ENDLIST") || strings.Count(list, "#EXTINF:") < 3 || strings.Contains(list, "secret") {
		t.Fatalf("%v %v %s", resp.Status, err, list)
	}
	for _, pos := range []string{"7", "0"} {
		run("-ss", pos, "-i", root, "-t", "2.5", "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
	}
}
