package mediarelay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// A continuous channel has a single upstream reader. Playlist reloads and
// overlapping segment requests must never open another upstream connection.
const (
	broadcastRoot   = "stream.m3u8"
	broadcastLimit  = 48 << 20
	broadcastWindow = 8
	fragmentWindow  = 12
)

type broadcastSegment struct {
	data, init         []byte
	mapID              int
	duration           time.Duration
	key, discontinuity bool
}

func (p broadcastSegment) name(seq int) string {
	if len(p.init) > 0 {
		return fmt.Sprintf("live-%d.m4s", seq)
	}
	return fmt.Sprintf("live-%d.ts", seq)
}

type broadcast struct {
	mu                           sync.Mutex
	ready                        chan struct{}
	parts                        []broadcastSegment
	first, skipped, size, target int
	ended                        bool
	priming                      bool
	latest                       time.Time
}

// OpenBroadcast probes without consuming the first access unit. The upstream
// request has its own timeout, separate from the lifetime of the local HLS URL.
func (l *Route) OpenBroadcast(life context.Context) (string, func(http.ResponseWriter, *http.Request, string), error) {
	input, err := l.connectBroadcast(life, 15*time.Second)
	if err != nil {
		return "", nil, err
	}
	owned := false
	defer func() {
		if !owned {
			input.close()
		}
	}()
	reader, resp := input.reader, input.resp
	start, _ := reader.Peek(10)
	var segment liveSegmenter
	switch {
	case bytes.HasPrefix(start, []byte("FLV")):
		segment = segmentFLVLive
	case len(start) > 0 && start[0] == 0x47:
		packets, _ := reader.Peek(377)
		if len(packets) == 377 && packets[188] == 0x47 && packets[376] == 0x47 {
			segment = segmentTSLive
		}
	case bytes.HasPrefix(bytes.TrimPrefix(start, []byte("\xef\xbb\xbf")), []byte("#EXTM3U")):
		// Extensionless playlists also need the correct WebView2 engine.
		// Serve the first manifest once, then use normal signed relay requests.
		const limit = 2 << 20
		data, err := io.ReadAll(io.LimitReader(reader, limit+1))
		if err != nil || len(data) > limit || resp.ContentLength > 0 && int64(len(data)) != resp.ContentLength {
			return "", nil, errors.New("invalid live playlist")
		}
		base, _ := url.Parse(l.source)
		if resp.Request != nil && resp.Request.URL != nil {
			base = resp.Request.URL
		}
		first := l.rewrite(string(data), base)
		route := *l
		route.root = broadcastRoot
		var used atomic.Bool
		return broadcastRoot, func(w http.ResponseWriter, r *http.Request, leaf string) {
			if leaf == broadcastRoot && r.Method == http.MethodGet && !used.Swap(true) {
				w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
				w.Header().Set("Cache-Control", "no-store")
				w.Header().Set("X-Content-Type-Options", "nosniff")
				io.WriteString(w, first)
				return
			}
			route.Serve(w, r, leaf)
		}, nil
	}
	if err := input.ctx.Err(); err != nil {
		return "", nil, err
	}
	if segment == nil {
		return l.Root(), l.Serve, nil
	}
	b := &broadcast{ready: make(chan struct{}), priming: true}
	owned = true
	go b.follow(life, l, input, segment)
	return broadcastRoot, b.serve, nil
}

func (b *broadcast) push(p broadcastSegment) error {
	if len(p.data) == 0 || len(p.init) > 1<<20 || len(p.data) > broadcastLimit-len(p.init) || p.duration <= 0 {
		return errors.New("invalid live segment")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return io.ErrClosedPipe
	}
	seq := b.first + len(b.parts)
	p.mapID = seq
	if seq == 0 && !p.key {
		return errors.New("missing live keyframe")
	}
	if len(b.parts) > 0 {
		last := b.parts[len(b.parts)-1]
		if bytes.Equal(last.init, p.init) {
			p.init, p.mapID = last.init, last.mapID
		} else {
			p.discontinuity = true
		}
	}
	if p.discontinuity && !p.key {
		return errors.New("missing keyframe after stream change")
	}
	// Count an initialization section once per distinct map in the window.
	if p.mapID == seq {
		b.size += len(p.init)
	}
	b.size += len(p.data)
	b.parts = append(b.parts, p)
	if n := len(b.parts) - 1; n > 0 && (len(p.init) == 0) != (len(b.parts[n-1].init) == 0) {
		// EXT-X-MAP has no reset tag. A TS fallback must not inherit an MP4 init.
		b.drop(n)
	}
	if b.priming {
		b.latest = time.Now()
	}
	window := broadcastWindow
	if len(p.init) > 0 && p.duration < time.Second {
		window = fragmentWindow
	}
	// Retain the leading random access point until the next one can take
	// its place. Bound even damaged streams with no further keyframes.
	for len(b.parts) > 1 {
		next := 1
		for next < len(b.parts) && !b.parts[next].key {
			next++
		}
		if len(b.parts)-next < window && b.size <= broadcastLimit && len(b.parts) <= 64 {
			break
		}
		if next == len(b.parts) {
			b.size -= len(p.data)
			b.parts[len(b.parts)-1] = broadcastSegment{}
			b.parts = b.parts[:len(b.parts)-1]
			return errors.New("live keyframe interval exceeds buffer")
		}
		b.drop(next)
	}
	b.target = max(b.target, 1, int(p.duration.Round(time.Second)/time.Second))
	if seq == 0 {
		close(b.ready)
	}
	return nil
}

// drop removes complete groups, leaving a random access point at the head.
func (b *broadcast) drop(n int) {
	for i, p := range b.parts[:n] {
		if p.discontinuity {
			b.skipped++
		}
		b.size -= len(p.data)
		if p.mapID != b.parts[i+1].mapID {
			b.size -= len(p.init)
		}
	}
	clear(b.parts[:n])
	b.parts = b.parts[n:]
	b.first += n
}

// A CDN can send many cached fragments in a burst. Wait for a short
// quiet interval, then start near the edge with up to three seconds of
// preroll plus the distance to the preceding random access point.
func (b *broadcast) prime(ctx context.Context) {
	deadline := time.Now().Add(500 * time.Millisecond)
	for {
		b.mu.Lock()
		if !b.priming || len(b.parts) == 0 || b.target > 1 {
			b.priming = false
			b.mu.Unlock()
			return
		}
		wait := min(time.Until(deadline), time.Until(b.latest.Add(80*time.Millisecond)))
		if wait <= 0 || b.ended {
			var ahead time.Duration
			for i := len(b.parts) - 1; i > 0; i-- {
				ahead += b.parts[i].duration
				if ahead >= 3*time.Second && b.parts[i].key {
					b.drop(i)
					break
				}
			}
			b.priming = false
			b.mu.Unlock()
			return
		}
		b.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (b *broadcast) finish() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.ended && len(b.parts) == 0 {
		close(b.ready)
	}
	b.ended = true
}

func (b *broadcast) serve(w http.ResponseWriter, r *http.Request, leaf string) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if leaf != broadcastRoot {
		b.mu.Lock()
		var data []byte
		mime := "video/mp2t"
		for i, p := range b.parts {
			if len(p.init) > 0 && leaf == fmt.Sprintf("init-%d.mp4", p.mapID) {
				data, mime = p.init, "video/mp4"
				break
			}
			if leaf == p.name(b.first+i) {
				if len(p.init) > 0 {
					mime = "video/mp4"
				}
				data = p.data
				break
			}
		}
		b.mu.Unlock()
		if data == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", mime)
		http.ServeContent(w, r, leaf, time.Time{}, bytes.NewReader(data))
		return
	}
	select {
	case <-r.Context().Done():
		return
	case <-b.ready:
		b.prime(r.Context())
	}
	b.mu.Lock()
	if len(b.parts) == 0 {
		b.mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	var list strings.Builder
	version := 3
	for _, p := range b.parts {
		if len(p.init) > 0 {
			version = 7
			break
		}
	}
	fmt.Fprintf(&list, "#EXTM3U\n#EXT-X-VERSION:%d\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", version, b.target, b.first, b.skipped)
	for i, p := range b.parts {
		if p.discontinuity {
			list.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		if len(p.init) > 0 && (i == 0 || p.mapID != b.parts[i-1].mapID || p.discontinuity) {
			fmt.Fprintf(&list, "#EXT-X-MAP:URI=\"init-%d.mp4\"\n", p.mapID)
		}
		fmt.Fprintf(&list, "#EXTINF:%.6f,\n%s\n", p.duration.Seconds(), p.name(b.first+i))
	}
	if b.ended {
		list.WriteString("#EXT-X-ENDLIST\n")
	}
	b.mu.Unlock()
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	io.WriteString(w, list.String())
}
