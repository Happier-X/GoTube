package main

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPhoneImageHeaders(t *testing.T) {
	for _, tc := range []struct{ host, referer string }{
		{"img3.doubanio.com", "https://movie.douban.com/"},
		{"IMG9.doubanio.com:443", "https://movie.douban.com/"},
		{"movie.douban.com", "https://movie.douban.com/"},
		{"lain.bgm.tv", "https://bgm.tv/"},
		{"img3.doubanio.com.example.org", ""},
		{"notdouban.com", ""},
		{"image.tmdb.org", ""},
	} {
		t.Run(tc.host, func(t *testing.T) {
			client := phoneImageClient(updateRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Referer() != tc.referer || r.Header.Get("If-None-Match") != "cached" {
					t.Errorf("unexpected image headers %v", r.Header)
				}
				if r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
					t.Error("site credentials sent to image host")
				}
				if tc.referer == "https://movie.douban.com/" &&
					(!strings.HasPrefix(r.UserAgent(), "GoTube/") || !strings.Contains(r.Header.Get("Accept"), "image/jpeg")) {
					t.Error("missing app or image format headers")
				}
				return updateResponse(http.StatusNotModified, ""), nil
			}))
			req, err := http.NewRequest("GET", "https://"+tc.host+"/poster.jpg", nil)
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("If-None-Match", "cached")
			req.Header.Set("Cookie", "session=test")
			req.Header.Set("Authorization", "Bearer test")
			res, err := client.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			res.Body.Close()
			if res.StatusCode != http.StatusNotModified || req.Referer() != "" || req.Header.Get("Cookie") == "" {
				t.Error("changed cache response or original request")
			}
		})
	}
}

func TestPhoneImageRedirect(t *testing.T) {
	client := phoneImageClient(updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Hostname() == "img3.doubanio.com" {
			res := updateResponse(http.StatusFound, "")
			res.Header.Set("Location", "https://images.example/cover")
			return res, nil
		}
		if r.Referer() != "" {
			t.Error("redirect leaked original URL")
		}
		return updateResponse(http.StatusOK, ""), nil
	}))
	res, err := client.Get("https://img3.doubanio.com/poster.jpg?token=test")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Error(res.StatusCode)
	}
	for _, raw := range []string{"http://img3.doubanio.com/poster.jpg", "https://user:pass@img3.doubanio.com/poster.jpg"} {
		if res, err := client.Get(raw); err == nil {
			res.Body.Close()
			t.Error("accepted unsafe URL")
		}
	}
}

func TestPhoneDetailReusesListCover(t *testing.T) {
	info := doubanInfo{CoverURL: "https://img3.doubanio.com/cover.jpg"}
	info.Pic.Normal = "https://img3.doubanio.com/normal.jpg"
	info.Pic.Large = "https://img3.doubanio.com/large.jpg"
	if got := info.posterURL(); got != info.Pic.Normal {
		t.Fatal(got)
	}
	info.Pic.Normal = "invalid"
	if got := info.posterURL(); got != info.CoverURL {
		t.Fatal(got)
	}
	info.CoverURL = ""
	if got := info.posterURL(); got != info.Pic.Large {
		t.Fatal(got)
	}
}

func TestPhoneWebPCover(t *testing.T) {
	data, err := base64.StdEncoding.DecodeString("UklGRiQAAABXRUJQVlA4IBgAAAAwAQCdASoBAAEAAwA0JaQAA3AA/vuUAAA=")
	if err != nil {
		t.Fatal(err)
	}
	img, err := ui.DecodeBitmapScaled(data, 360)
	if err != nil {
		t.Fatal(err)
	}
	if w, h := img.Size(); w != 1 || h != 1 {
		t.Errorf("unexpected cover size %dx%d", w, h)
	}
}
