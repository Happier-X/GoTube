package mediarelay

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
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
)

type broadcastSegment struct {
	data          []byte
	duration      time.Duration
	discontinuity bool
}

type broadcast struct {
	mu                           sync.Mutex
	ready                        chan struct{}
	parts                        []broadcastSegment
	first, skipped, size, target int
	ended                        bool
}

// OpenBroadcast probes a live channel off the UI thread. Peek preserves the
// container header and the first access unit even on a non-seekable stream.
func (l *Route) OpenBroadcast(life context.Context) (string, func(http.ResponseWriter, *http.Request, string), error) {
	if !l.allowed(l.source) {
		return "", nil, errors.New("invalid live source")
	}
	ctx, cancel := context.WithCancel(life)
	timer := time.AfterFunc(15*time.Second, cancel)
	owned := false
	defer func() {
		if !owned {
			timer.Stop()
			cancel()
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.source, nil)
	if err != nil {
		return "", nil, err
	}
	for k, v := range l.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := l.fetch(req, 0)
	if err != nil {
		return "", nil, err
	}
	defer func() {
		if !owned {
			resp.Body.Close()
		}
	}()
	span, total, valid := relaySpan(resp)
	if !valid || span.first != 0 || span.last != total-1 {
		return "", nil, errors.New("live source unavailable")
	}
	reader := bufio.NewReader(resp.Body)
	start, _ := reader.Peek(10)
	var segment func(context.Context, io.Reader, func([]byte, time.Duration, bool) error) error
	switch {
	case bytes.HasPrefix(start, []byte("FLV")):
		segment = segmentFLV
	case len(start) > 0 && start[0] == 0x47:
		packets, _ := reader.Peek(377)
		if len(packets) == 377 && packets[188] == 0x47 && packets[376] == 0x47 {
			segment = segmentTS
		}
	case bytes.HasPrefix(bytes.TrimPrefix(start, []byte("\xef\xbb\xbf")), []byte("#EXTM3U")):
		// Extensionless playlists also need the correct WebView2 engine.
		// Serve the first manifest once, then use normal signed relay requests.
		const limit = 2 << 20
		data, err := io.ReadAll(io.LimitReader(reader, limit+1))
		if err != nil || len(data) > limit || total > 0 && int64(len(data)) != total {
			return "", nil, errors.New("invalid live playlist")
		}
		base := req.URL
		if resp.Request != nil {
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
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}
	if segment == nil {
		// A progressive video still needs ordinary seekable Range requests.
		return l.Root(), l.Serve, nil
	}
	b := &broadcast{ready: make(chan struct{})}
	owned = true
	go func() {
		defer cancel()
		defer timer.Stop()
		defer resp.Body.Close()
		// An EOF, parse failure or stalled stream ends this playlist. The live
		// player owns reconnect and line rotation, including its retry budget.
		_ = segment(ctx, reader, func(data []byte, d time.Duration, disc bool) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := b.push(data, d, disc); err != nil {
				return err
			}
			timer.Reset(15 * time.Second)
			return nil
		})
		b.finish()
	}()
	return broadcastRoot, b.serve, nil
}

func (b *broadcast) push(data []byte, d time.Duration, disc bool) error {
	if len(data) == 0 || len(data) > broadcastLimit || d <= 0 {
		return errors.New("invalid live segment")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ended {
		return io.ErrClosedPipe
	}
	for len(b.parts) >= broadcastWindow || b.size+len(data) > broadcastLimit {
		old := b.parts[0]
		if old.discontinuity {
			b.skipped++
		}
		b.size -= len(old.data)
		b.parts[0] = broadcastSegment{}
		b.parts = b.parts[1:]
		b.first++
	}
	b.parts = append(b.parts, broadcastSegment{data, d, disc})
	b.target = max(b.target, 2, int(d.Round(time.Second)/time.Second))
	b.size += len(data)
	if b.first == 0 && len(b.parts) == 1 {
		close(b.ready)
	}
	return nil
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
		for i, p := range b.parts {
			if leaf == fmt.Sprintf("live-%d.ts", b.first+i) {
				data = p.data
				break
			}
		}
		b.mu.Unlock()
		if data == nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "video/mp2t")
		http.ServeContent(w, r, leaf, time.Time{}, bytes.NewReader(data))
		return
	}
	select {
	case <-r.Context().Done():
		return
	case <-b.ready:
	}
	b.mu.Lock()
	if len(b.parts) == 0 {
		b.mu.Unlock()
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	var list strings.Builder
	fmt.Fprintf(&list, "#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:%d\n#EXT-X-DISCONTINUITY-SEQUENCE:%d\n", b.target, b.first, b.skipped)
	for i, p := range b.parts {
		if p.discontinuity {
			list.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		fmt.Fprintf(&list, "#EXTINF:%.6f,\nlive-%d.ts\n", p.duration.Seconds(), b.first+i)
	}
	if b.ended {
		list.WriteString("#EXT-X-ENDLIST\n")
	}
	b.mu.Unlock()
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	io.WriteString(w, list.String())
}
