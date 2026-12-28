package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
)

// Only URLs returned by this process may bypass HTTPS playback policy.
var relayRoots struct {
	sync.Mutex
	urls [256]string
	next int
}

func registeredRelay(raw string) bool {
	if !strings.HasPrefix(raw, "http://127.0.0.1:") {
		return false
	}
	relayRoots.Lock()
	defer relayRoots.Unlock()
	for _, v := range relayRoots.urls {
		if v == raw {
			return true
		}
	}
	return false
}

var mediaRelayWrap = defaultMediaRelayWrap
var jsonParseGet = defaultJSONParseGet

func defaultJSONParseGet(ctx context.Context, endpoint string, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 Chrome/120.0 Mobile Safari/537.36")
	for k, v := range mergeHeaderMaps(headers, nil) {
		req.Header.Set(k, v)
	}
	resp, err := (&http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: nil, MaxConnsPerHost: 2}}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, spiderIssue("play")
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1<<20))
}

func rawURLField(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s), strings.TrimSpace(s) != ""
	}
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		for i := 1; i < len(list); i += 2 {
			if strings.TrimSpace(list[i]) != "" {
				return strings.TrimSpace(list[i]), true
			}
		}
	}
	return "", false
}

var inlineHeaderPattern = regexp.MustCompile(`@([A-Za-z][A-Za-z0-9-]*)=([^@]+)`)
var inlineHeaderSuffix = regexp.MustCompile(`^(?:@[A-Za-z][A-Za-z0-9-]*=[^@]+)+$`)

func defaultMediaRelayWrap(ctx context.Context, raw string, headers map[string]string) (string, error) {
	var out string
	if err := mygo.Native(moonAndroidPlugin).Call(ctx, "mediaRelay", map[string]any{"url": raw, "headers": headers}, &out); err != nil || out == "" {
		return "", errSpider
	}
	return out, nil
}

// preparePlayableMedia unwraps TVBox inline headers and routes HTTP or header-bound
// streams through the phone's loopback media relay so MediaPlayer can play them.
func (c *apiClient) preparePlayableMedia(ctx context.Context, raw string, headers map[string]string) (string, error) {
	cleanURL, inline := splitInlineHeaders(raw)
	merged := mergeHeaderMaps(headers, inline)
	u, err := url.Parse(cleanURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
		return "", spiderIssue("play")
	}

	if registeredRelay(cleanURL) {
		return cleanURL, nil
	}
	if !cmsEpisodeLink(cleanURL) {
		return "", spiderIssue("play")
	}
	if len(merged) == 0 && u.Scheme == "https" {
		return cleanURL, nil
	}
	wrapped, err := mediaRelayWrap(ctx, cleanURL, merged)
	if err != nil || wrapped == "" {
		return "", spiderIssue("play")
	}
	relayRoots.Lock()
	relayRoots.urls[relayRoots.next] = wrapped
	relayRoots.next = (relayRoots.next + 1) % len(relayRoots.urls)
	relayRoots.Unlock()
	return wrapped, nil
}

func splitInlineHeaders(raw string) (string, map[string]string) {
	raw = strings.TrimSpace(raw)
	headers := map[string]string{}
	if idx := strings.Index(raw, "@"); idx > 0 {
		prefix, suffix := raw[:idx], raw[idx:]
		if inlineHeaderSuffix.MatchString(suffix) {
			for _, m := range inlineHeaderPattern.FindAllStringSubmatch(suffix, -1) {
				if len(m[1]) <= 32 && len(m[2]) <= 1024 {
					if h := safePlaybackHeader(m[1]); h != "" {
						headers[h] = strings.TrimSpace(m[2])
					}
				}
			}
			raw = prefix
		}
	}
	return raw, headers
}

func safePlaybackHeader(name string) string {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "referer":
		return "Referer"
	case "user-agent":
		return "User-Agent"
	case "origin":
		return "Origin"
	case "accept":
		return "Accept"
	}
	return ""
}

func mergeHeaderMaps(base, over map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range base {
		if h := safePlaybackHeader(k); h != "" && strings.TrimSpace(v) != "" {
			out[h] = strings.TrimSpace(v)
		}
	}
	for k, v := range over {
		if h := safePlaybackHeader(k); h != "" && strings.TrimSpace(v) != "" {
			out[h] = strings.TrimSpace(v)
		}
	}
	return out
}

func parseHeaderJSON(raw json.RawMessage) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	out := map[string]string{}
	if json.Unmarshal(raw, &out) == nil {
		return out
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && text != "" {
		_ = json.Unmarshal([]byte(text), &out)
	}
	return out
}

func directVideoLike(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	p := strings.ToLower(u.Path)
	return strings.HasSuffix(p, ".m3u8") || strings.HasSuffix(p, ".mp4") || strings.HasSuffix(p, ".mkv") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".flv") || strings.Contains(p, "/m3u8/")
}

func pickBoxParse(parses []boxParse, flag, playURL string) *boxParse {
	if strings.HasPrefix(playURL, "json:") {
		raw := strings.TrimSpace(strings.TrimPrefix(playURL, "json:"))
		if validParseEndpoint(raw) {
			return &boxParse{Type: 1, URL: raw}
		}
	}
	for i := range parses {
		p := &parses[i]
		if p.Type != 1 || !validParseEndpoint(p.URL) {
			continue
		}
		if len(p.Flags) > 0 {
			found := false
			for _, f := range p.Flags {
				if f == flag && flag != "" {
					found = true
				}
			}
			if !found {
				continue
			}
		}
		return p
	}
	return nil
}

func validParseEndpoint(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Hostname() == "" || u.Port() != "" {
		return false
	}
	if privateHost(u.Hostname()) || strings.Contains(u.Hostname(), "..") {
		return false
	}
	return strings.Contains(u.Hostname(), ".")
}

// jsonParseEpisode resolves a parse/jx page URL through the subscription JSON parser.
func (c *apiClient) jsonParseEpisode(ctx context.Context, rawURL, flag, playURL string, parses []boxParse, headers map[string]string) (string, map[string]string) {
	rule := pickBoxParse(parses, flag, playURL)
	if rule == nil {
		return "", nil
	}
	endpoint := rule.URL
	if strings.Contains(endpoint, "{url}") {
		endpoint = strings.ReplaceAll(endpoint, "{url}", url.QueryEscape(rawURL))
	} else {
		sep := "?"
		if strings.Contains(endpoint, "?") {
			sep = "&"
		}
		endpoint = endpoint + sep + "url=" + url.QueryEscape(rawURL)
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	data, err := jsonParseGet(ctx, endpoint, mergeHeaderMaps(rule.Headers, nil))
	if err != nil {
		return "", nil
	}
	var body struct {
		URL    json.RawMessage `json:"url"`
		Header json.RawMessage `json:"header"`
		Data   *struct {
			URL    json.RawMessage `json:"url"`
			Header json.RawMessage `json:"header"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &body) != nil {
		return "", nil
	}
	var u, h = body.URL, body.Header
	if len(u) == 0 && body.Data != nil {
		u, h = body.Data.URL, body.Data.Header
	}
	var target string
	if json.Unmarshal(u, &target) != nil || strings.TrimSpace(target) == "" {
		return "", nil
	}
	clean, inline := splitInlineHeaders(target)
	if !validHTTPURL(clean) {
		return "", nil
	}
	return clean, mergeHeaderMaps(headers, mergeHeaderMaps(parseHeaderJSON(h), inline))
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}
