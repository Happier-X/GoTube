package lounge

import (
	"context"
	"crypto/rand"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"syscall"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mediarelay"
)

const mediaPath = "/v1/media/"

// A paired device receives opaque IDs for the current play result only.
// HLS child paths are signed by each route, never supplied as arbitrary URLs.
type playbackRoutes struct {
	ctx      context.Context
	cancel   context.CancelFunc
	routes   map[string]*mediarelay.Route
	captions captionSearch
}

func (s *session) stopRelay() {
	if s.playback != nil {
		s.playback.cancel()
		s.playback = nil
	}
}

// Called with the catalog lock. No network requests until a TV needs fallback.
func (c *Catalog) bindStreams(s *session, streams []stream) {
	s.stopRelay()
	if c.media == nil {
		c.media = mediaClient()
	}
	ctx, stop := context.WithCancel(context.Background())
	s.playback = &playbackRoutes{ctx: ctx, cancel: stop, routes: map[string]*mediarelay.Route{},
		captions: captionSearch{client: c.media, episode: s.playing}}
	for i, v := range streams {
		route := mediarelay.New(c.media, v.URL, v.Headers, PublicURL)
		id := rand.Text()
		s.playback.routes[id] = route
		streams[i].Relay = mediaPath + id + "/" + route.Root()
	}
}

func (c *Catalog) closeMedia() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range c.lists {
		s.stopRelay()
	}
	if c.media != nil {
		c.media.CloseIdleConnections()
	}
}

func publicSocket(addr string) bool {
	ap, err := netip.ParseAddrPort(addr)
	if err != nil || ap.Port() != 443 {
		return false
	}
	ip := ap.Addr().Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	if ip.Is6() {
		return netip.MustParsePrefix("2000::/3").Contains(ip) && !netip.MustParsePrefix("2002::/16").Contains(ip) && !netip.MustParsePrefix("2001::/32").Contains(ip)
	}
	return ip.As4()[0] != 0 && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) && !netip.MustParsePrefix("198.18.0.0/15").Contains(ip)
}

func mediaClient() *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(_, addr string, _ syscall.RawConn) error {
		if !publicSocket(addr) {
			return invalid
		}
		return nil
	}}
	return &http.Client{Transport: &http.Transport{DialContext: dialer.DialContext, ForceAttemptHTTP2: true, MaxConnsPerHost: 6, MaxIdleConns: 12, IdleConnTimeout: 30 * time.Second, ResponseHeaderTimeout: 10 * time.Second, TLSHandshakeTimeout: 8 * time.Second, MaxResponseHeaderBytes: 64 << 10}, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || !PublicURL(req.URL.String()) || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

func (s *Server) serveMedia(w http.ResponseWriter, r *http.Request) {
	device := s.device(r.Header.Get("Authorization"))
	if device.ID == "" {
		w.WriteHeader(401)
		return
	}
	id, leaf, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, mediaPath), "/")
	if !ok || r.URL.RawQuery != "" || r.URL.RawPath != "" || len(leaf) > 12000 || strings.Contains(leaf, "/") {
		w.WriteHeader(404)
		return
	}
	select {
	case s.mediaSlots <- struct{}{}:
		defer func() { <-s.mediaSlots }()
	default:
		w.WriteHeader(429)
		return
	}
	c := s.catalog
	c.mu.Lock()
	var route *mediarelay.Route
	var life context.Context
	var captions *captionSearch
	if session := c.lists[device.ID]; session != nil && session.playback != nil {
		route = session.playback.routes[id]
		life = session.playback.ctx
		captions = &session.playback.captions
	}
	c.mu.Unlock()
	if route == nil || c.Current != nil && !c.Current() {
		w.WriteHeader(404)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(life, cancel)
	defer stop()
	if life.Err() != nil {
		w.WriteHeader(404)
		return
	}
	w.Header().Del("Content-Type")
	if leaf == "subtitles" || strings.HasPrefix(leaf, "caption-") {
		captions.serve(ctx, w, r, leaf)
		return
	}
	// A film can run longer than the API write timeout. Refresh only as bytes flow.
	route.Serve(mediaWriter{w}, r.WithContext(ctx), leaf)
}

type mediaWriter struct{ http.ResponseWriter }

func (w mediaWriter) Write(b []byte) (int, error) {
	_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(30 * time.Second))
	return w.ResponseWriter.Write(b)
}
