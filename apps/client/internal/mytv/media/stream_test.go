package media

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/testmedia"
)

func TestMKVStream(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg required for synthetic MKV fixture")
	}
	probe, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Skip("ffprobe required for fragment validation")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "track.srt"), []byte("1\n00:00:00,200 --> 00:00:01,900\nGoTube test\n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := testmedia.MKV(t.Context(), ffmpeg, "track.srt", "20", "movie.mkv")
	cmd.Dir = dir
	if output, e := cmd.CombinedOutput(); e != nil {
		t.Fatalf("%v %s", e, output)
	}
	raw, e := os.ReadFile(filepath.Join(dir, "movie.mkv"))
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "movie.mkv", time.Time{}, bytes.NewReader(raw))
	}))
	defer server.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream, err := Open(ctx, server.Client(), server.URL+"/movie.mkv", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(stream.Audio) != 2 || len(stream.Subtitles) != 1 {
		t.Fatal(stream.Audio, stream.Subtitles)
	}
	get := func(target string) []byte {
		resp, err := http.Get(target)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			t.Fatal(resp.Status)
		}
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	root := strings.TrimSuffix(stream.URL, "stream.m3u8")
	if !bytes.Contains(get(stream.URL), []byte("media.m3u8")) {
		t.Fatal("missing variant")
	}
	playlist := string(get(root + "media.m3u8"))
	data := get(root + "init.mp4")
	count := 0
	for _, leaf := range strings.Split(playlist, "\n") {
		if strings.HasPrefix(leaf, "mkv/") {
			data = append(data, get(root+leaf)...)
			count++
		}
	}
	if count < 2 {
		t.Fatal(playlist)
	}
	if caption := stream.Caption(stream.Subtitles[0].TrackNum, time.Second); !strings.Contains(caption, "GoTube test") {
		t.Fatal("caption", caption)
	}
	check := exec.Command(probe, "-v", "error", "-show_entries", "stream=codec_name", "-of", "csv=p=0", "pipe:0")
	check.Stdin = bytes.NewReader(data)
	output, err := check.CombinedOutput()
	if err != nil || !bytes.Contains(output, []byte("h264")) || !bytes.Contains(output, []byte("aac")) {
		t.Fatal(err, string(output))
	}
	decode := exec.Command(ffmpeg, "-v", "error", "-xerror", "-i", "pipe:0", "-max_muxing_queue_size", "4096", "-f", "null", "-")
	decode.Stdin = bytes.NewReader(data)
	if report, e := decode.CombinedOutput(); e != nil {
		t.Fatal(e, string(report))
	}
	for _, audio := range stream.Audio {
		if audio.TrackNum == stream.Active {
			continue
		}
		second, e := Open(ctx, server.Client(), server.URL+"/movie.mkv", audio.TrackNum)
		if e != nil || second.Active != audio.TrackNum {
			t.Fatal("audio selection", e)
		}
	}
	req, _ := http.NewRequest("GET", stream.URL, nil)
	req.Header.Set("Origin", "https://untrusted.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("foreign origin accepted")
	}
}
