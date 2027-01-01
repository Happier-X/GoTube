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
	for _, name := range []string{"flv", "mpegts", "hevc-ts", "hevc-flv"} {
		t.Run(name, func(t *testing.T) {
			format, encoder := name, codec
			hevc := strings.HasPrefix(name, "hevc-")
			if hevc {
				format = "mpegts"
				switch {
				case bytes.Contains(encoders, []byte("libkvazaar ")):
					encoder = "libkvazaar"
				case bytes.Contains(encoders, []byte("libx265 ")):
					encoder = "libx265"
				default:
					t.Skip("requires HEVC encoder")
				}
			}
			fragmented := format == "flv" || hevc
			ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
			defer cancel()
			var stderr bytes.Buffer
			makeStream := exec.CommandContext(ctx, ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-t", "7", "-c:v", encoder, "-g", "50", "-c:a", "aac", "-f", format, "pipe:1")
			if encoder == "libx265" {
				args := makeStream.Args
				makeStream.Args = append(args[:len(args)-1], "-x265-params", "keyint=50:min-keyint=50:scenecut=0:open-gop=0:pools=2", "pipe:1")
			}
			makeStream.Stderr = &stderr
			raw, err := makeStream.Output()
			if err != nil {
				t.Fatal(err, stderr.String())
			}
			if name == "hevc-flv" {
				remux := exec.CommandContext(ctx, ff, "-v", "error", "-i", "pipe:0", "-c", "copy", "-f", "flv", "pipe:1")
				remux.Stdin = bytes.NewReader(raw)
				raw, err = remux.Output()
				if err != nil {
					t.Skip("this FFmpeg cannot mux enhanced HEVC FLV")
				}
				format = "flv"
			}
			// Hold the connection open. The first playlist must arrive before EOF.
			in, out := io.Pipe()
			defer out.Close()
			var calls atomic.Int32
			client := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
				n := calls.Add(1)
				if r.Header.Get("Range") != "" || r.UserAgent() != "LiveTest" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected stream request headers")
				}
				// Simulate a CDN that first replays the cached prefix, then
				// continues. A permanent rejection ends this test broadcast.
				if n >= 3 {
					return &http.Response{StatusCode: 403, Header: http.Header{}, Body: http.NoBody, Request: r}, nil
				}
				if n == 2 {
					return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(raw)), ContentLength: int64(len(raw)), Request: r}, nil
				}
				context.AfterFunc(r.Context(), func() { in.Close() })
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"application/octet-stream"}}, Body: in, ContentLength: -1, Request: r}, nil
			})}
			sent := make(chan error, 1)
			go func() { _, err := out.Write(raw[:len(raw)/2]); sent <- err }()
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
			pattern := "live-[0-9]+[.]ts"
			if fragmented {
				pattern = "live-[0-9]+[.]m4s"
				match := regexp.MustCompile(`#EXT-X-MAP:URI="(init-[0-9]+[.]mp4)"`).FindStringSubmatch(last)
				if len(match) != 2 || !strings.Contains(first, "#EXT-X-MAP") || format == "flv" && !strings.Contains(last, "#EXT-X-TARGETDURATION:1\n") {
					t.Fatal(first, last)
				}
				init := read(strings.TrimSuffix(root, "stream.m3u8") + match[1])
				if hevc && !bytes.Contains(init, []byte("hvcC")) {
					t.Fatal("missing HEVC configuration")
				}
				if !bytes.Contains(init, []byte("ftyp")) || !bytes.Contains(init, []byte("moov")) {
					t.Fatal("invalid init")
				}
			}
			if format == "mpegts" && !strings.Contains(last, "#EXT-X-DISCONTINUITY\n") {
				t.Fatal("missing reconnect", last)
			}
			parts := regexp.MustCompile(pattern).FindAllString(last, -1)
			if len(parts) < 3 || !strings.Contains(last, "#EXT-X-ENDLIST") {
				t.Fatal(last)
			}
			for _, part := range parts {
				data := read(strings.TrimSuffix(root, "stream.m3u8") + part)
				if fragmented {
					if !bytes.Contains(data, []byte("moof")) || !bytes.Contains(data, []byte("mdat")) {
						t.Fatal("invalid fMP4", part)
					}
				} else if len(data) == 0 || len(data)%188 != 0 || data[0] != 0x47 {
					t.Fatal("invalid segment", part)
				}
			}
			// Read exactly as an HLS client would, including subsequent local GETs.
			decode := exec.CommandContext(ctx, ff, "-v", "error", "-xerror", "-i", root, "-map", "0:v:0", "-map", "0:a:0", "-f", "null", "-")
			if msg, err := decode.CombinedOutput(); err != nil {
				t.Fatalf("decode %v: %s", err, msg)
			}
			if calls.Load() != 3 {
				t.Fatalf("opened %d upstream connections", calls.Load())
			}
		})
	}
}
