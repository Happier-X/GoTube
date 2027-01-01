package main

import (
	"strings"
	"testing"
)

func TestOfficialPlayerMediaURL(t *testing.T) {
	previous := previewLANHTTP
	previewLANHTTP = "1"
	t.Cleanup(func() { previewLANHTTP = previous })

	for _, tc := range []struct {
		url  string
		want string
	}{
		{"https://cdn.example/movie.m3u8?sign=value", ""},
		{" https://site.example/base/movie.mp4 ", ""},
		{"https://site.example/api/proxy-m3u8?url=media", ""},
		{"https://site.example/api/proxy/vod/m3u8?url=media", "VOD 代理"},
		{"https://site.example/base/api/proxy/vod/m3u8?url=media", "VOD 代理"},
		{"https://other.example/api/proxy/vod/m3u8?url=media", ""},
		{"http://192.168.1.2/movie.mp4", "HTTPS"},
		{"https://user:pass@site.example/movie.mp4", "没有有效"},
	} {
		t.Run(tc.url, func(t *testing.T) {
			got := mediaURLProblem(tc.url, "https://site.example/base")
			if (tc.want == "" && got != "") || (tc.want != "" && !strings.Contains(got, tc.want)) {
				t.Fatalf("mediaURLProblem = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPreviewLoopbackMediaOrigin(t *testing.T) {
	const site = "http://127.0.0.1:17857"
	old := previewLANHTTP
	t.Cleanup(func() { previewLANHTTP = old })
	for _, flag := range []string{"", "1"} {
		previewLANHTTP = flag
		for _, file := range []string{"/demo.mp4", "/demo.m3u8?sig=a%2Bb"} {
			if got := mediaURLProblem(site+file, site); (got == "") != (flag == "1") {
				t.Errorf("preview=%q file=%s: %s", flag, file, got)
			}
		}
		for _, pair := range [][2]string{
			{site + "/demo.mp4", "https://127.0.0.1:17857"},
			{site + "/demo.mp4", "http://127.0.0.1:17858"},
			{site + "/demo.mp4", "https://site.example"},
			{site + "/api/proxy/vod/m3u8", site},
			{"http://192.168.1.2/demo.mp4", "http://192.168.1.2"},
			{"http://user@127.0.0.1:17857/demo.mp4", site},
		} {
			if mediaURLProblem(pair[0], pair[1]) == "" {
				t.Errorf("unexpected media origin: %v", pair)
			}
		}
	}
}

func TestAndroidDirectVODFallback(t *testing.T) {
	client := &apiClient{base: "https://site.example/base"}
	const hls = "https://devstreaming-cdn.apple.com/videos/streaming/examples/adv_dv_atmos/main.m3u8"
	for _, tc := range []struct {
		name, episode string
		proxy         bool
		want          string
	}{
		{"generated site proxy", hls, true, hls},
		{"direct HLS", hls, false, ""},
		{"direct MP4", "https://cdn.example/video.mp4", true, ""},
		{"plain HTTP", "http://cdn.example/video.m3u8", true, ""},
		{"URL credentials", "https://user:pass@cdn.example/video.m3u8", true, ""},
		{"existing proxy", "/api/proxy/vod/m3u8?url=" + hls, true, ""},
		{"relative site URL", "video.m3u8", true, ""},
		{"absolute site URL", "https://site.example/base/video.m3u8", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail := &searchResult{Source: "cms", ProxyMode: tc.proxy, Episodes: []string{tc.episode}}
			source := client.vodURL(detail, 0)
			if got := androidDirectVODFallback(detail, 0, source, client.base); got != tc.want {
				t.Fatalf("fallback = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAndroidPlaybackFailureOnlyShowsNativeCode(t *testing.T) {
	for fault, hint := range map[string]string{"video_freeze": "画面冻结", "software_decode_lag": "持续掉帧"} {
		message := androidPlaybackFailure("Media3 ERROR_CODE_DECODING_FAILED " + fault)
		if !strings.Contains(message, hint) || !strings.Contains(message, "解码器") {
			t.Fatalf("%s must trigger decoder recovery, got %q", fault, message)
		}
	}
	if got := androidPlaybackFailure("MediaPlayer error 1/-1004"); !strings.Contains(got, "1/-1004") {
		t.Fatalf("missing native error code in %q", got)
	}
	if got := androidPlaybackFailure("IOException: https://site.example/video?token=secret"); strings.Contains(got, "secret") {
		t.Fatal("raw native exception leaked")
	}
}
