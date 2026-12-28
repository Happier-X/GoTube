package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const browserUA = "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36"

var (
	shareURLAssign = regexp.MustCompile(`(?i)(?:var|const|let)\s+(?:url|vid)\s*=\s*["']([^"']+)["']`)
	shareM3U8Full  = regexp.MustCompile(`https?://[^\s"'<>\\]+\.m3u8[^\s"'<>\\]*`)
	shareM3U8Rel   = regexp.MustCompile(`["'](/[^"']*\.m3u8[^"']*)["']`)
	sharePlayerObj = regexp.MustCompile(`(?i)player_\w+\s*=\s*(\{.+?\})\s*</script>`)
)

var shareHTTP = func() *http.Client {
	c := newPublicHTTP(func(addr string) bool {
		a, err := netip.ParseAddrPort(addr)
		return err == nil && publicMediaAddress(a)
	})
	c.Timeout = 8 * time.Second
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > 3 || !cmsEpisodeLink(req.URL.String()) || (via[len(via)-1].URL.Scheme == "https" && req.URL.Scheme != "https") {
			return errCMS
		}
		return nil
	}
	return c
}()
var sharePageFetch = fetchSharePage

// ensureDirectMediaURL resolves HTML /share/ pages that CMS providers expose as
// episode links into their embedded m3u8 stream so MediaPlayer never receives HTML.
func (c *apiClient) ensureDirectMediaURL(ctx context.Context, d *searchResult, index int) error {
	if !hasPlaybackEpisode(*d, index) {
		return nil
	}
	raw := strings.TrimSpace(d.Episodes[index])
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	if !looksLikeWebPage(u) {
		// Direct media or API links are handled by their existing paths.
		return nil
	}
	if !cmsEpisodeLink(raw) {
		return errCMS
	}
	media, headers, err := resolveShareMediaURL(ctx, raw)
	if err != nil {
		return errors.New("片源网页未返回可用播放地址")
	}
	wrapped, err := c.preparePlayableMedia(ctx, media, headers)
	if err != nil {
		return err
	}
	d.Episodes[index] = wrapped
	return nil
}

func looksLikeWebPage(u *url.URL) bool {
	p := strings.ToLower(u.Path)
	if strings.HasSuffix(p, ".mp4") || strings.HasSuffix(p, ".mkv") || strings.HasSuffix(p, ".m3u8") || strings.HasSuffix(p, ".flv") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".mp3") {
		return false
	}
	if strings.Contains(p, "/m3u8/") || strings.Contains(p, "/api/") {
		return false
	}
	return strings.Contains(p, "/share/") || strings.Contains(p, "/play/") || strings.HasSuffix(p, ".html") || strings.HasSuffix(p, ".htm")
}

func fetchSharePage(ctx context.Context, raw string) (string, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", "", err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	resp, err := shareHTTP.Do(req)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", "", errors.New("share status")
	}
	ct := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ct, "mpegurl") || strings.Contains(ct, "video/") {
		return "#EXTM3U", resp.Request.URL.String(), nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	return string(data), resp.Request.URL.String(), nil
}

func resolveShareMediaURL(ctx context.Context, pageURL string) (string, map[string]string, error) {
	html, finalURL, err := sharePageFetch(ctx, pageURL)
	if err != nil {
		return "", nil, err
	}
	if strings.HasPrefix(strings.TrimSpace(html), "#EXTM3U") {
		return finalURL, nil, nil
	}
	base, err := url.Parse(finalURL)
	if err != nil {
		return "", nil, err
	}
	var candidate string
	for _, m := range shareURLAssign.FindAllStringSubmatch(html, -1) {
		if v := cleanShareURL(base, m[1]); v != "" && looksMediaURL(v) {
			candidate = v
			break
		}
	}
	if candidate == "" {
		if m := sharePlayerObj.FindStringSubmatch(html); len(m) > 1 {
			var obj struct {
				URL string `json:"url"`
			}
			if json.Unmarshal([]byte(m[1]), &obj) == nil {
				if v := cleanShareURL(base, obj.URL); v != "" && looksMediaURL(v) {
					candidate = v
				}
			}
		}
	}
	if candidate == "" {
		for _, m := range shareM3U8Full.FindAllString(html, -1) {
			if v := cleanShareURL(base, m); v != "" {
				candidate = v
				break
			}
		}
	}
	if candidate == "" {
		for _, m := range shareM3U8Rel.FindAllStringSubmatch(html, -1) {
			if v := cleanShareURL(base, m[1]); v != "" {
				candidate = v
				break
			}
		}
	}
	if candidate == "" {
		return "", nil, errors.New("no media in share page")
	}
	// Send Referer through the loopback relay so signed/CDN anti-leech checks pass.
	return candidate, map[string]string{"Referer": finalURL}, nil
}

func cleanShareURL(base *url.URL, raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.HasPrefix(raw, "data:") || strings.HasPrefix(raw, "javascript:") {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	resolved := base.ResolveReference(u)
	if !cmsEpisodeLink(resolved.String()) {
		return ""
	}
	return resolved.String()
}

func looksMediaURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return strings.Contains(strings.ToLower(u.Path+"?"+u.RawQuery), ".m3u8") || strings.Contains(strings.ToLower(u.Path), ".mp4")
}
