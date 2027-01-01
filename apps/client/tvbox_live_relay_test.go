//go:build windows

package main

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestLiveRelay(t *testing.T) {
	const origin = "http://mygo.localhost"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	v, err := (liveLine{title: "频道", raw: "https://stream.example/base/a.m3u8", headers: map[string]string{"User-Agent": "Player", "Referer": "https://list.example/", "Origin": "https://list.example", "Authorization": "bad", "Cookie": "bad"}}).play(ctx)
	if err != nil {
		t.Fatal(err)
	}
	client := newCMSHTTP()
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.UserAgent() != "Player" || r.Referer() != "https://list.example/" || r.Header.Get("Origin") != "https://list.example" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected media headers")
		}
		var resp *http.Response
		switch r.URL.String() {
		case v.media:
			resp = updateResponse(200, "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=1500\n./high")
		case "https://stream.example/base/high":
			resp = updateResponse(200, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-MAP:URI=\"../init\"\n#EXT-X-BYTERANGE:4@2\nhttps://cdn.example/seg?s=1\nhttps://127.0.0.1/private")
		case "https://stream.example/init":
			resp = updateResponse(200, "init")
		case "https://cdn.example/seg?s=1":
			if r.Header.Get("Range") != "bytes=2-5" {
				t.Error("missing range")
			}
			resp = updateResponse(206, "data")
			resp.Header.Set("Content-Range", "bytes 2-5/10")
		default:
			t.Error("unexpected request")
			return nil, errCMS
		}
		resp.Request = r
		return resp, nil
	})
	root, err := openLiveRelay(ctx, client, v.media, v.headers)
	if err != nil {
		t.Fatal(err)
	}
	base := strings.TrimSuffix(root, "stream.m3u8")
	local := &http.Client{Timeout: 5 * time.Second}
	defer local.CloseIdleConnections()
	read := func(leaf string, status int, from string) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, "GET", base+leaf, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", from)
		if status == 206 {
			req.Header.Set("Range", "bytes=2-5")
		}
		resp, err := local.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status || (status < 400 && resp.Header.Get("Access-Control-Allow-Origin") != origin) {
			t.Fatal(resp.Status)
		}
		if status == 206 && resp.Header.Get("Content-Range") != "bytes 2-5/10" {
			t.Fatal(resp.Header)
		}
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}
	master := strings.Split(read("stream.m3u8", 200, origin), "\n")
	if len(master) != 3 || strings.Contains(master[2], "https:") {
		t.Fatal(master)
	}
	list := strings.Split(read(master[2], 200, origin), "\n")
	if len(list) != 6 || list[1] != "#EXT-X-VERSION:4" || list[5] != "blocked" {
		t.Fatal(list)
	}
	init := regexp.MustCompile(`URI="([^"]+)"`).FindStringSubmatch(list[2])
	if len(init) != 2 || read(init[1], 200, origin) != "init" || read(list[4], 206, origin) != "data" {
		t.Fatal(list)
	}
	read("stream.m3u8", 404, "https://other.example")
	read("blocked", 404, origin)
	read(list[4]+"x", 404, origin)
}

func TestLiveRelayContinuous(t *testing.T) {
	life, stop := context.WithCancel(t.Context())
	defer stop()

	client := newCMSHTTP()
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		res := updateResponse(200, "stream bytes")
		res.Request = r
		res.Header.Set("Content-Type", "video/mp4")
		return res, nil
	})
	addr, err := openLiveRelay(life, client, "https://stream.example/live", map[string]string{"User-Agent": "Live"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.Get(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil || string(b) != "stream bytes" || res.Header.Get("Content-Type") != "video/mp4" {
		t.Fatal(err, res.Status)
	}
}
