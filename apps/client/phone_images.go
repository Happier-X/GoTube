package main

import (
	"errors"
	"net/http"
	"strings"
	"time"

	_ "golang.org/x/image/webp" // Register WebP for MyGo's bitmap decoder.
)

// Keep image downloads independent of the signed-in site client. MyGo handles
// the disk cache, conditional requests and retries for all netimage views.
func phoneImageClient(base http.RoundTripper) *http.Client {
	return &http.Client{Transport: phoneImageTransport{base}, Timeout: 15 * time.Second}
}

type phoneImageTransport struct{ base http.RoundTripper }

func (t phoneImageTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !isAllowedPlaybackURL(req.URL.String()) {
		return nil, errors.New("不支持的图片地址")
	}
	// Re-evaluate the destination on every redirect. Do not forward a previous
	// image URL (which may contain a signed query) as the next Referer.
	r := req.Clone(req.Context())
	r.Header.Del("Referer")
	r.Header.Del("Authorization")
	r.Header.Del("Cookie")
	host := strings.ToLower(r.URL.Hostname())
	switch {
	case host == "douban.com", strings.HasSuffix(host, ".douban.com"), strings.HasSuffix(host, ".doubanio.com"):
		r.Header.Set("User-Agent", doubanUserAgent)
		r.Header.Set("Accept", "image/jpeg,image/png,image/webp,image/*;q=0.8")
		r.Header.Set("Referer", doubanOrigin+"/")
	case host == "bangumi.lol", strings.HasSuffix(host, ".bangumi.lol"), strings.HasSuffix(host, ".bgm.tv"), strings.HasSuffix(host, ".bangumi.tv"):
		r.Header.Set("Referer", "https://bgm.tv/")
	}
	return t.base.RoundTrip(r)
}
