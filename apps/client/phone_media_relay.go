package main

import (
	"bytes"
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
	urls      [256]string
	originals [256]string
	variants  [256][]string
	next      int
}

func registeredRelay(raw string) bool {
	if !strings.HasPrefix(raw, "http://127.0.0.1:") {
		return false
	}
	relayRoots.Lock()
	defer relayRoots.Unlock()
	root, _, _ := strings.Cut(raw, "?")
	for i, v := range relayRoots.urls {
		if v == raw {
			return true
		}
		if v == root {
			for _, child := range relayRoots.variants[i] {
				if raw == child {
					return true
				}
			}
		}
	}
	return false
}

// Keep only the current set of signed variant URLs for a registered master.
// The native relay checks the signature again on every request.
func rememberRelayVariants(master string, items []streamQuality) {
	relayRoots.Lock()
	defer relayRoots.Unlock()
	for i, v := range relayRoots.urls {
		if v == master {
			children := make([]string, 0, len(items))
			for _, item := range items {
				children = append(children, item.URL)
			}
			relayRoots.variants[i] = children
		}
	}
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

// A TVBox array contains either URLs or alternating quality labels and URLs.
func playbackURLs(raw json.RawMessage) []string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	if raw[0] != '[' {
		var single string
		if json.Unmarshal(raw, &single) == nil && strings.TrimSpace(single) != "" {
			return []string{strings.TrimSpace(single)}
		}
		return nil
	}
	// The enclosing reply already validated this JSON. Stream the array
	// so an oversized tail cannot allocate a slice for every placeholder.
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil
	}
	// Missing labels, numeric qualities and empty entries can all shift
	// the label/URL pairs. Only eligible URLs consume the eight slots.
	var out []string
	haveShare := false
	seen := map[string]bool{}
	var entry json.RawMessage
	var value, label, id string
	count := 0
	for dec.More() {
		if dec.Decode(&entry) != nil {
			return nil
		}
		count++
		if len(entry) == 0 || entry[0] != '"' || json.Unmarshal(entry, &value) != nil {
			continue
		}
		value = strings.TrimSpace(value)
		switch count {
		case 1:
			label = value
		case 2:
			id = value
		}
		if !strings.Contains(value, "://") {
			continue
		}
		clean, _ := splitInlineHeaders(value)
		if !cmsEpisodeLink(clean) {
			continue
		}
		// Only the first drive page is used for the manual fallback.
		// Further share links must not crowd out a later playable file.
		if _, share := parseDriveShare(clean); share {
			if haveShare {
				continue
			}
			haveShare = true
		}
		key := androidMediaKey(clean)
		if key != "" && !seen[key] {
			seen[key] = true
			out = append(out, value)
			if len(out) == 8 {
				break
			}
		}
	}
	// A legacy label/value pair may contain an opaque parser ID. Preserve
	// that fallback only for a nonempty string pair with no eligible URL.
	if len(out) == 0 && count%2 == 0 && label != "" && !strings.ContainsAny(label, ":/\\") {
		clean, _ := splitInlineHeaders(id)
		if clean != "" && !strings.Contains(clean, ":") && !strings.HasPrefix(clean, "/") {
			return []string{id}
		}
	}
	return out
}

var inlineHeaderPattern = regexp.MustCompile(`@([A-Za-z][A-Za-z0-9-]*)=([^@]+)`)
var inlineHeaderSuffix = regexp.MustCompile(`^(?:@[A-Za-z][A-Za-z0-9-]*=[^@]+)+$`)

func defaultMediaRelayWrap(ctx context.Context, raw string, headers map[string]string, adBlock bool) (string, error) {
	var out string
	if err := mygo.Native(moonAndroidPlugin).Call(ctx, "mediaRelay", map[string]any{"url": raw, "headers": headers, "adBlock": adBlock}, &out); err != nil || out == "" {
		return "", errSpider
	}
	return out, nil
}

// Preserve the original identity for quality discovery and duplicate detection.
func relayMaster(raw string) string {
	if !strings.HasPrefix(raw, "http://127.0.0.1:") {
		return raw
	}
	relayRoots.Lock()
	defer relayRoots.Unlock()
	for i, v := range relayRoots.urls {
		if v == raw && relayRoots.originals[i] != "" {
			return relayRoots.originals[i]
		}
	}
	return raw
}

func (c *apiClient) playableVOD(ctx context.Context, d *searchResult, index int) string {
	raw := c.vodURL(d, index)
	if !d.live && !d.ProxyMode && c.playbackSettings != nil && isPlaylist(raw) && !registeredRelay(raw) {
		if media, err := c.preparePlayableMedia(ctx, raw, nil); err == nil {
			return media
		}
	}
	return raw
}

// preparePlayableMedia unwraps TVBox inline headers and routes HTTP or header-bound
// streams through the phone's loopback media relay so MediaPlayer can play them.
func (c *apiClient) preparePlayableMedia(ctx context.Context, raw string, headers map[string]string) (string, error) {
	return c.prepareMedia(ctx, raw, headers, false)
}

// A variant declared by EXT-X-STREAM-INF is HLS even without a file suffix.
func (c *apiClient) prepareMedia(ctx context.Context, raw string, headers map[string]string, knownHLS bool) (string, error) {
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
	direct := len(merged) == 0 && u.Scheme == "https"
	adBlock := c.playbackSettings != nil && (!direct || knownHLS || isPlaylist(cleanURL)) && !c.playbackSettings.loadSettings().DisablePlaybackAdBlock
	if direct && !adBlock {
		return cleanURL, nil
	}
	wrapped, err := mediaRelayWrap(ctx, cleanURL, merged, adBlock)
	if err != nil || wrapped == "" {
		if direct {
			return cleanURL, nil
		}
		return "", spiderIssue("play")
	}
	relayRoots.Lock()
	relayRoots.urls[relayRoots.next] = wrapped
	relayRoots.variants[relayRoots.next] = nil
	relayRoots.originals[relayRoots.next] = ""
	if direct {
		relayRoots.originals[relayRoots.next] = cleanURL
	}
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
	for _, src := range []map[string]string{base, over} {
		for k, v := range src {
			if h := safePlaybackHeader(k); h != "" && strings.TrimSpace(v) != "" && !strings.ContainsAny(v, "\r\n") {
				out[h] = strings.TrimSpace(v)
			}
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
	return isDirectVideoFile(p) || strings.HasSuffix(p, ".m3u8") || strings.HasSuffix(p, ".ts") || strings.HasSuffix(p, ".flv") || strings.Contains(p, "/m3u8/")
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
func (c *apiClient) jsonParseEpisode(ctx context.Context, rawURL, flag, playURL string, parses []boxParse, headers map[string]string) ([]mediaChoice, error) {
	rule := pickBoxParse(parses, flag, playURL)
	if rule == nil {
		return nil, nil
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
		return nil, nil
	}
	reply, ok := decodePlayback(data)
	if !ok {
		return nil, nil
	}
	if !reply.needsParse {
		if choices := reply.directChoices(headers, true); len(choices) > 0 {
			return choices, nil
		}
	}
	return nil, reply.shareError()
}

func validHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil
}
