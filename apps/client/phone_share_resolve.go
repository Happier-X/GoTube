package main

import (
	"bytes"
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

	"golang.org/x/net/html"
)

const browserUA = "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Mobile Safari/537.36"

var (
	shareURLAssign = regexp.MustCompile(`(?i)(?:var|const|let)\s+(?:url|vid)\s*=\s*["']([^"']+)["']`)
	// Match the entire proxy link before a nested https:// in its query.
	shareM3U8      = regexp.MustCompile(`(?i)(?:["'](?:/[^"'\r\n]*|[^\s"'<>]+)\.m3u8[^"'\r\n]*["']|https?://[^\s"'<>\\]+\.m3u8[^\s"'<>\\]*)`)
	sharePlayerObj = regexp.MustCompile(`(?is)player_\w+\s*=\s*(\{.*?\})\s*;?\s*$`)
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
// episode links into their embedded media so MediaPlayer never receives HTML.
func (c *apiClient) ensureDirectMediaURL(ctx context.Context, d *searchResult, index int) error {
	if !hasPlaybackEpisode(*d, index) {
		return nil
	}
	raw := strings.TrimSpace(d.Episodes[index])
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return nil
	}
	if !sharePagePath(u) {
		return nil
	}
	if !cmsEpisodeLink(raw) {
		return errCMS
	}
	// A file suffix skips the HTML fetch, never the share host check.
	if isDirectVideoFile(u.Path) {
		return nil
	}
	// Use only parsers distributed for this exact source. Never send a
	// playback ticket or a remote detail to another site's resolver.
	if d.cmsBackupAPI != "" && !d.ProxyMode && len(d.PlaybackURLs) == 0 && c.cmsBackupAllowed(*d) {
		c.direct.mu.Lock()
		plan := c.direct.plan
		var rules []boxParse
		if plan != nil {
			if site := plan.site(d.Source); site != nil && site.API == d.cmsBackupAPI && site.Plugin == nil {
				rules = site.Parses
			}
		}
		c.direct.mu.Unlock()
		if len(rules) > 0 {
			choices, issue := c.jsonParseEpisode(ctx, raw, d.cmsFlag, "", rules, nil)
			if issue != nil {
				return issue
			}
			if len(choices) > 0 {
				return c.chooseMedia(ctx, plan, d, index, choices, nil)
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
	}
	media, headers, err := resolveShareMediaURL(ctx, raw)
	if err != nil {
		return errors.New("片源网页未返回可用播放地址")
	}
	wrapped, err := c.preparePlayableMedia(ctx, media, headers)
	if err != nil {
		return err
	}
	d.setEpisodeMedia(index, wrapped)
	return nil
}

func sharePagePath(u *url.URL) bool {
	p := strings.ToLower(u.Path)
	if strings.HasSuffix(p, ".m3u8") || strings.HasSuffix(p, ".flv") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".mp3") {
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
	parts := parseSharePage(base, html)
	var candidate string
	for _, m := range shareURLAssign.FindAllStringSubmatch(parts.text, -1) {
		raw := decodeShareLiteral(m[1])
		if v := shareMediaCandidate(base, raw); v != "" {
			candidate = v
			break
		}
	}
	if candidate == "" {
		candidate = parts.player
	}
	if candidate == "" {
		candidate = parts.video
	}
	if candidate == "" {
		for _, m := range shareM3U8.FindAllString(parts.text, -1) {
			raw := decodeShareLiteral(strings.Trim(m, `"'`))
			v := shareMediaCandidate(base, raw)
			if v == "" {
				continue
			}
			if explicitScheme.MatchString(raw) {
				candidate = v
				break
			}
			if candidate == "" {
				candidate = v
			}
		}
	}
	if candidate == "" {
		candidate = parts.link
	}
	if candidate == "" {
		return "", nil, errors.New("no media in share page")
	}
	// Send Referer through the loopback relay so signed/CDN anti-leech checks pass.
	return candidate, map[string]string{"Referer": finalURL}, nil
}

func decodeShareLiteral(raw string) string {
	if strings.Contains(raw, `\`) && json.Unmarshal([]byte(`"`+raw+`"`), &raw) != nil {
		return ""
	}
	return raw
}

type sharePageParts struct {
	text, player, video, link string
}

// Only HTML attributes need character decoding. Script strings may contain
// signed URLs that must stay intact.
func parseSharePage(base *url.URL, body string) sharePageParts {
	var parts sharePageParts
	var text strings.Builder
	z := html.NewTokenizer(strings.NewReader(body))
	ignored := ""
	inScript := false
	for {
		kind := z.Next()
		switch kind {
		case html.ErrorToken:
			parts.text = text.String()
			return parts
		case html.TextToken:
			if ignored == "" {
				raw := z.Raw()
				if inScript {
					raw = withoutShareComments(raw)
				}
				if parts.player == "" {
					parts.player = sharePlayerSource(base, raw)
				}
				text.Write(raw)
				text.WriteByte('\n')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if string(name) == "script" {
				inScript = false
			}
			if string(name) == ignored {
				ignored = ""
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			if ignored != "" {
				continue
			}
			tag := z.Token()
			switch tag.Data {
			case "picture", "audio", "style", "textarea", "title":
				if kind == html.StartTagToken {
					ignored = tag.Data
				}
				continue
			case "script":
				inScript = isShareScript(tag)
				continue
			case "img", "track":
				continue
			}
			if tag.Data == "video" || tag.Data == "source" {
				if parts.video == "" {
					parts.video = shareTagSource(base, tag)
				}
			} else if parts.link == "" {
				parts.link = shareTagSource(base, tag)
			}
		}
	}
}

func isShareScript(tag html.Token) bool {
	for _, attr := range tag.Attr {
		if attr.Key == "type" {
			mime, _, _ := strings.Cut(strings.ToLower(attr.Val), ";")
			mime = strings.TrimSpace(mime)
			return mime == "" || mime == "module" || strings.HasSuffix(mime, "javascript") || strings.HasSuffix(mime, "ecmascript")
		}
	}
	return true
}

// Mask comments without joining the tokens on either side. The tokenizer
// owns raw, so allocate a copy only if we actually encounter a comment.
func withoutShareComments(raw []byte) []byte {
	var out []byte
	var quote byte
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c == '\\' {
			i++
			continue
		}
		if quote != 0 {
			if c == quote {
				quote = 0
			}
			continue
		}
		if c == '"' || c == '\'' || c == '`' {
			quote = c
			continue
		}
		if c != '/' || i+1 >= len(raw) {
			continue
		}
		end := len(raw)
		switch raw[i+1] {
		case '/':
			if n := bytes.IndexAny(raw[i+2:], "\r\n\u2028\u2029"); n >= 0 {
				end = i + 2 + n
			}
		case '*':
			if n := bytes.Index(raw[i+2:], []byte("*/")); n >= 0 {
				end = i + 4 + n
			}
		default:
			continue
		}
		if out == nil {
			out = bytes.Clone(raw)
		}
		for j := i; j < end; j++ {
			out[j] = ' '
		}
		i = end - 1
	}
	if out != nil {
		return out
	}
	return raw
}

// Match one script at a time so trailing JS cannot absorb the next player
// object into a single invalid JSON value.
func sharePlayerSource(base *url.URL, script []byte) string {
	m := sharePlayerObj.FindSubmatch(script)
	var obj struct{ URL string }
	if m == nil || json.Unmarshal(m[1], &obj) != nil {
		return ""
	}
	return shareMediaCandidate(base, obj.URL)
}

func nonVideoShareType(value string) bool {
	kind, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(value)), "/")
	return kind == "audio" || kind == "image"
}

func shareTagSource(base *url.URL, tag html.Token) string {
	var src, setup, property, content string
	var lazy []string
	for _, a := range tag.Attr {
		switch a.Key {
		case "type", "as":
			if nonVideoShareType(a.Val) {
				return ""
			}
		case "src":
			if tag.Data == "video" || tag.Data == "source" {
				src = a.Val
			}
		case "href":
			if tag.Data == "a" || tag.Data == "link" {
				src = a.Val
			}
		case "data-src", "data-url", "data-file", "data-video", "data-m3u8":
			lazy = append(lazy, a.Val)
		case "data-setup":
			setup = a.Val
		case "property":
			property = strings.ToLower(a.Val)
		case "content":
			content = a.Val
		}
	}
	if tag.Data == "meta" && (property == "og:video" || property == "og:video:url" || property == "og:video:secure_url") {
		src = content
	}
	if v := shareMediaCandidate(base, src); v != "" {
		return v
	}
	if setup != "" {
		var config struct {
			Sources []struct{ Src, Type string }
		}
		if json.Unmarshal([]byte(setup), &config) == nil {
			for _, s := range config.Sources {
				if !nonVideoShareType(s.Type) {
					lazy = append(lazy, s.Src)
				}
			}
		}
	}
	for _, raw := range lazy {
		if v := shareMediaCandidate(base, raw); v != "" {
			return v
		}
	}
	return ""
}

func shareMediaCandidate(base *url.URL, raw string) string {
	if v := cleanShareURL(base, raw); v != "" && looksMediaURL(v) {
		return v
	}
	return ""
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
	if isDirectVideoFile(u.Path) || strings.HasSuffix(strings.ToLower(u.Path), ".m3u8") {
		return true
	}
	// Inspect proxy targets without re-encoding the signed outer query.
	for key, values := range u.Query() {
		switch strings.ToLower(key) {
		case "url", "src", "file", "playurl", "video", "stream", "target", "path", "m3u8":
			target, err := url.Parse(values[0])
			if err == nil && strings.HasSuffix(strings.ToLower(target.Path), ".m3u8") && cmsEpisodeLink(u.ResolveReference(target).String()) {
				return true
			}
		}
	}
	return false
}
