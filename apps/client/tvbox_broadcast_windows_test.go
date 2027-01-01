package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWindowsBroadcastRoutes(t *testing.T) {
	for _, path := range []string{"1.flv", "live", "iptv.ts?token=t", "watch?fmt=flv"} {
		if !probeBroadcast("https://stream.example/" + path) {
			t.Fatal(path)
		}
	}
	for _, path := range []string{"a.M3U8?token=t", "manifest.mpd", "a.mp4", "a.webm"} {
		if probeBroadcast("https://stream.example/" + path) {
			t.Fatal(path)
		}
	}
}

func TestWindowsBroadcastPlayback(t *testing.T) {
	ff, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg required for synthetic streaming test")
	}
	encoders, err := exec.Command(ff, "-hide_banner", "-encoders").Output()
	codec := "libx264"
	if err != nil || !bytes.Contains(encoders, []byte("libx264 ")) {
		if !bytes.Contains(encoders, []byte("libopenh264 ")) {
			t.Skip("FFmpeg needs libx264 or libopenh264")
		}
		codec = "libopenh264"
	}
	for _, format := range []string{"flv", "mpegts"} {
		t.Run(format, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
			defer cancel()
			var stderr bytes.Buffer
			makeStream := exec.CommandContext(ctx, ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-t", "7", "-c:v", codec, "-g", "50", "-c:a", "aac", "-f", format, "pipe:1")
			makeStream.Stderr = &stderr
			raw, err := makeStream.Output()
			if err != nil {
				t.Fatal(err, stderr.String())
			}
			// Hold the connection open. The first playlist must arrive before EOF.
			in, out := io.Pipe()
			defer out.Close()
			var calls atomic.Int32
			client := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				if r.Header.Get("Range") != "" || r.UserAgent() != "LiveTest" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected stream request headers")
				}
				context.AfterFunc(r.Context(), func() { in.Close() })
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: in, ContentLength: -1, Request: r}, nil
			})}
			sent := make(chan error, 1)
			go func() { _, err := out.Write(raw); sent <- err }()
			video := &libraryPlayback{media: "https://stream.example/channel?key=hidden", live: true, headers: map[string]string{"User-Agent": "LiveTest", "Cookie": "bad", "Authorization": "bad"}}
			root, err := openBroadcast(ctx, client, video)
			if err != nil || !strings.HasSuffix(root, "/stream.m3u8") {
				t.Fatal(root, err)
			}
			local := &http.Client{Timeout: 4 * time.Second}
			defer local.CloseIdleConnections()
			read := func(addr string) []byte {
				req, _ := http.NewRequestWithContext(ctx, "GET", addr, nil)
				req.Header.Set("Origin", "http://mygo.localhost")
				resp, err := local.Do(req)
				if err != nil {
					t.Fatal(err)
				}
				defer resp.Body.Close()
				if resp.StatusCode != 200 || resp.Header.Get("Access-Control-Allow-Origin") != "http://mygo.localhost" {
					t.Fatal(resp.Status)
				}
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					t.Fatal(err)
				}
				return body
			}
			first := string(read(root))
			if !strings.Contains(first, "#EXTINF:") || strings.Contains(first, "#EXT-X-ENDLIST") || strings.Contains(first, "hidden") {
				t.Fatal(first)
			}
			if err := <-sent; err != nil {
				t.Fatal(err)
			}
			out.Close()
			var last string
			for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
				last = string(read(root))
				if strings.Contains(last, "#EXT-X-ENDLIST") {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			parts := regexp.MustCompile("live-[0-9]+[.]ts").FindAllString(last, -1)
			if len(parts) < 3 || !strings.Contains(last, "#EXT-X-ENDLIST") {
				t.Fatal(last)
			}
			for _, part := range parts {
				data := read(strings.TrimSuffix(root, "stream.m3u8") + part)
				if len(data) == 0 || len(data)%188 != 0 || data[0] != 0x47 {
					t.Fatal("invalid segment", part)
				}
			}
			// Read exactly as an HLS client would, including subsequent local GETs.
			decode := exec.CommandContext(ctx, ff, "-v", "error", "-xerror", "-i", root, "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
			if msg, err := decode.CombinedOutput(); err != nil {
				t.Fatalf("decode %v: %s", err, msg)
			}
			if calls.Load() != 1 {
				t.Fatalf("opened %d upstream connections", calls.Load())
			}
		})
	}
}
