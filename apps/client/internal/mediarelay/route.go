// Adapted from MyDouyin ce63a428cf4f internal/media/proxy.go (Apache-2.0).
// GoTube uses its public HTTPS transport and a separate route per player.
package mediarelay

import (
	"bufio"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

type Route struct {
	// FilterVODAds is set before serving a Windows VOD playback only.
	FilterVODAds bool
	client       *http.Client
	source, root string
	headers      map[string]string
	key          [32]byte
	allowed      func(string) bool
}

// New binds a fixed source and filtered headers to one playback. The caller
// supplies its public-only HTTP transport and the matching destination policy.
func New(client *http.Client, source string, headers map[string]string, allowed func(string) bool) *Route {
	route := &Route{client: client, source: source, headers: maps.Clone(headers), allowed: allowed, root: "stream"}
	if isPlaylist(source) || strings.Contains(strings.ToLower(source), ".m3u8") {
		route.root += ".m3u8"
	}
	rand.Read(route.key[:])
	return route
}
func (l *Route) Root() string { return l.root }
func isPlaylist(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".m3u8")
}

// Only the current manifest can introduce new targets. Do not accept a URL
// supplied by the WebView or a different playback session.
func (l *Route) signature(raw string) string {
	mac := hmac.New(sha256.New, l.key[:])
	io.WriteString(mac, raw)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

func (l *Route) target(leaf string) string {
	if leaf == l.root {
		return l.source
	}
	sig, encoded, ok := strings.Cut(leaf, ".")
	if !ok {
		return ""
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || !hmac.Equal([]byte(sig), []byte(l.signature(string(data)))) {
		return ""
	}
	return string(data)
}

func (l *Route) Serve(w http.ResponseWriter, r *http.Request, leaf string) {
	raw := l.target(leaf)
	// Carry timeline protection inside the signed child, scoped to this request.
	if target, synced := strings.CutPrefix(raw, "\x00"); synced {
		raw = target
		local := *l
		local.FilterVODAds = false
		l = &local
	}
	if !l.allowed(raw) {
		http.NotFound(w, r)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, raw, nil)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	for key, v := range l.headers {
		req.Header.Set(key, v)
	}
	req.Header.Set("Accept-Encoding", "identity")
	requested := r.Header.Get("Range")
	want, valid := parseRelayRange(requested)
	if len(r.Header.Values("Range")) > 1 || requested != "" && !valid {
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return
	}
	if requested != "" && !isPlaylist(raw) {
		req.Header.Set("Range", requested)
	}
	resp, err := l.fetch(req, 2)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer func() {
		if resp != nil {
			resp.Body.Close()
		}
	}()
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		if size, ok := strings.CutPrefix(resp.Header.Get("Content-Range"), "bytes */"); ok {
			if _, err := strconv.ParseUint(size, 10, 63); err == nil {
				w.Header().Set("Content-Range", "bytes */"+size)
			}
		}
		w.WriteHeader(resp.StatusCode)
		return
	}
	span, total, ok := relaySpan(resp)
	if !ok {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	body := bufio.NewReader(resp.Body)
	if r.Method == http.MethodGet && span.first == 0 {
		prefix, _ := body.Peek(10)
		if isPlaylist(raw) || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl") || strings.HasPrefix(strings.TrimPrefix(string(prefix), "\ufeff"), "#EXTM3U") {
			// A range probe must not expose a partial or unrewritten playlist.
			if resp.StatusCode == 206 && span.last != total-1 {
				resp.Body.Close()
				req.Header.Del("Range")
				resp, err = l.fetch(req, 1)
				if err != nil {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				span, total, ok = relaySpan(resp)
				if !ok || span.first != 0 || span.last != total-1 {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				body = bufio.NewReader(resp.Body)
			}
			const limit = 2 << 20
			data, err := io.ReadAll(io.LimitReader(body, limit+1))
			if err != nil || len(data) > limit || total > 0 && int64(len(data)) != total || !strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(string(data), "\ufeff")), "#EXTM3U") {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			base := req.URL
			if resp.Request != nil {
				base = resp.Request.URL
			}
			playlist := l.rewrite(string(data), base)
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, playlist)
			return
		}
	}
	// Some CDNs ignore Range and return the whole file. Satisfy small
	// seeks locally, never download an unbounded prefix just to discard it.
	if resp.StatusCode == 200 && requested != "" && total > 0 && r.Method == http.MethodGet {
		target := want.bounds(total)
		if target.first >= total {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", total))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if target.first <= relayResumeWindow {
			if _, err := io.CopyN(io.Discard, body, target.first); err != nil {
				w.WriteHeader(502)
				return
			}
			span = target
			resp.StatusCode = 206
			resp.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", span.first, span.last, total))
			resp.Header.Set("Accept-Ranges", "bytes")
		}
	}
	if resp.StatusCode == 206 {
		expected := relayRange{0, total - 1}
		if requested != "" {
			expected = want.bounds(total)
		}
		if span.first != expected.first || span.last > expected.last || isPlaylist(raw) || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
	}
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	if total > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(span.last-span.first+1, 10))
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodGet {
		if total > 0 {
			l.copyRange(w, req, resp, body, span, total)
			resp = nil // copyRange owns the body, including replacement responses.
		} else {
			io.Copy(w, body)
		}
	}
}

var liveURIAttr = regexp.MustCompile(`URI="([^"]+)"`)

func (l *Route) rewrite(body string, base *url.URL) string {
	synced := l.FilterVODAds && externalRendition.MatchString(body)
	if l.FilterVODAds && !synced {
		body = filterVODPlaylist(body)
	}
	child := func(raw string) string {
		target, err := base.Parse(strings.TrimSpace(raw))
		if err != nil || !l.allowed(target.String()) || len(target.String()) > 8192 {
			return "blocked"
		}
		raw = target.String()
		if synced {
			raw = "\x00" + raw
		}
		return l.signature(raw) + "." + base64.RawURLEncoding.EncodeToString([]byte(raw))
	}
	minVersion := 0
	if strings.Contains(body, "#EXT-X-BYTERANGE:") {
		minVersion = 4
		if strings.Contains(body, "#EXT-X-INDEPENDENT-SEGMENTS") {
			minVersion = 6
		}
	}
	hasVersion := strings.Contains(body, "#EXT-X-VERSION:")
	var out strings.Builder
	for line := range strings.Lines(strings.TrimPrefix(body, "\ufeff")) {
		line = strings.TrimSpace(line)
		switch {
		case line == "#EXTM3U" && minVersion > 0 && !hasVersion:
			line = fmt.Sprintf("#EXTM3U\n#EXT-X-VERSION:%d", minVersion)
		case minVersion > 0 && strings.HasPrefix(line, "#EXT-X-VERSION:"):
			if v, err := strconv.Atoi(strings.TrimPrefix(line, "#EXT-X-VERSION:")); err == nil && v < minVersion {
				line = fmt.Sprintf("#EXT-X-VERSION:%d", minVersion)
			}
		case strings.HasPrefix(line, "#"):
			line = liveURIAttr.ReplaceAllStringFunc(line, func(m string) string { return `URI="` + child(m[5:len(m)-1]) + `"` })
		case line != "":
			line = child(line)
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.String()
}
