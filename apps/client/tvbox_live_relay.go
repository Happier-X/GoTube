// Adapted from MyDouyin ce63a428cf4f internal/media/proxy.go (Apache-2.0).
// GoTube uses its public HTTPS transport and a separate route per player.
package main

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo/ui"
)

func (a *app) playHeaderMedia(video *libraryPlayback, prefs settings, chrome androidPlayback) {
	a.playHeaderMediaAt(video, prefs, chrome, 0, func(videoState) {})
}

func (a *app) playHeaderMediaAt(video *libraryPlayback, prefs settings, chrome androidPlayback, position int64, save func(videoState)) {
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	client := newCMSHTTP()
	// A continuous stream may outlive a normal API request.
	client.Timeout = 0
	client.Transport.(*http.Transport).ResponseHeaderTimeout = 12 * time.Second
	source, err := openLiveRelay(life, client, video.media, video.headers)
	if err != nil {
		ui.Text("无法启动本机播放中继，请返回目录重试").Style(dangerStyle)
		if chrome.recovery != nil {
			ui.Current().Post(func() { chrome.recovery.fail("无法启动本机播放中继", a.playbackActive()) })
		}
		return
	}
	// The original URL passed platformMediaURLProblem before this view opened.
	a.playResolvedMedia(source, position, prefs, video.live, nil, chrome, save)
}

type liveRelay struct {
	client       *http.Client
	source, root string
	headers      map[string]string
	key          [32]byte
}

func openLiveRelay(ctx context.Context, client *http.Client, source string, headers map[string]string) (string, error) {
	if !cmsMediaURL(source) {
		return "", errCMS
	}
	route := &liveRelay{client: client, source: source, root: "stream", headers: mergeHeaderMaps(nil, headers)}
	if isPlaylist(source) || strings.Contains(strings.ToLower(source), ".m3u8") {
		route.root += ".m3u8"
	}
	rand.Read(route.key[:])
	base, err := media.ServeLocal(ctx, client, "live", route.serve)
	if err != nil {
		return "", err
	}
	return base + route.root, nil
}

// Only the current manifest can introduce new targets. Do not accept a URL
// supplied by the WebView or a different playback session.
func (l *liveRelay) signature(raw string) string {
	mac := hmac.New(sha256.New, l.key[:])
	io.WriteString(mac, raw)
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)[:16])
}

func (l *liveRelay) target(leaf string) string {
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

func (l *liveRelay) serve(w http.ResponseWriter, r *http.Request, leaf string) {
	raw := l.target(leaf)
	if !cmsMediaURL(raw) {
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
	if v := r.Header.Get("Range"); v != "" {
		// A media element probes extensionless streams with bytes=0-.
		// Request a full response so an HLS manifest can still be identified.
		if leaf != l.root || v != "bytes=0-" {
			req.Header.Set("Range", v)
		}
	}
	resp, err := l.client.Do(req)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	body := bufio.NewReader(resp.Body)
	if r.Method == http.MethodGet && resp.StatusCode == http.StatusOK {
		prefix, _ := body.Peek(10)
		if isPlaylist(raw) || strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "mpegurl") || strings.HasPrefix(strings.TrimPrefix(string(prefix), "\ufeff"), "#EXTM3U") {
			const limit = 2 << 20
			data, err := io.ReadAll(io.LimitReader(body, limit+1))
			if err != nil || len(data) > limit {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			playlist := l.rewrite(string(data), req.URL)
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			io.WriteString(w, playlist)
			return
		}
	}
	for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
		if v := resp.Header.Get(key); v != "" {
			w.Header().Set(key, v)
		}
	}
	w.WriteHeader(resp.StatusCode)
	if r.Method == http.MethodGet {
		io.Copy(w, body)
	}
}

var liveURIAttr = regexp.MustCompile(`URI="([^"]+)"`)

func (l *liveRelay) rewrite(body string, base *url.URL) string {
	child := func(raw string) string {
		target, err := base.Parse(strings.TrimSpace(raw))
		if err != nil || !cmsMediaURL(target.String()) || len(target.String()) > 8192 {
			return "blocked"
		}
		raw = target.String()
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
