// Adapted from MyDouyin internal/media/proxy_cache.go (Apache-2.0). See internal/mytv/NOTICE.
package mediarelay

import (
	"container/list"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

const (
	vodBlockSize  = 256 << 10
	vodBlockCount = (24 << 20) / vodBlockSize
)

// CachedVODClient scopes the cache to one playback. A cold read stays a
// single streaming request, including Media3's initial GET without Range.
func CachedVODClient(life context.Context, client *http.Client, source string) *http.Client {
	if client == nil {
		client = http.DefaultClient
	}
	if life == nil {
		life = context.Background()
	}
	cp := *client
	t := &vodCacheTransport{life: life, source: source, base: cp.Transport}
	if t.base == nil {
		t.base = http.DefaultTransport
	}
	cp.Transport = t
	context.AfterFunc(life, func() { t.mu.Lock(); defer t.mu.Unlock(); t.reset(nil) })
	return &cp
}

type vodCacheTransport struct {
	life    context.Context
	source  string
	base    http.RoundTripper
	mu      sync.Mutex
	current *vodVersion
	blocks  list.List
}

type vodVersion struct {
	key           [32]byte
	total         int64
	tag, modified string
	header        http.Header
}

type vodBlock struct {
	start int64
	data  []byte
}

func (t *vodCacheTransport) reset(v *vodVersion) {
	t.current = v
	t.blocks.Init()
}

// A version pointer also acts as a generation token for outstanding readers.
// Keep only one header variant so additional credentials cannot multiply the budget.
func (t *vodCacheTransport) put(v *vodVersion, pos int64, p []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current != v || t.life.Err() != nil {
		return
	}
write:
	for len(p) > 0 {
		var b *vodBlock
		var touch *list.Element
		limit := len(p)
		for e := t.blocks.Front(); e != nil; e = e.Next() {
			x := e.Value.(*vodBlock)
			// Concurrent cold reads may have populated part of this span.
			if x.start > pos {
				limit = int(min(int64(limit), x.start-pos))
				continue
			}
			if off := pos - x.start; off < int64(len(x.data)) {
				n := min(len(p), len(x.data)-int(off))
				t.blocks.MoveToFront(e)
				pos += int64(n)
				p = p[n:]
				continue write
			}
			if pos == x.start+int64(len(x.data)) && len(x.data) < vodBlockSize {
				b = x
				touch = e
			}
		}
		if touch != nil {
			t.blocks.MoveToFront(touch)
		} else {
			if t.blocks.Len() == vodBlockCount {
				b = t.blocks.Remove(t.blocks.Back()).(*vodBlock)
				b.data = b.data[:0]
			} else {
				b = &vodBlock{data: make([]byte, 0, vodBlockSize)}
			}
			b.start = pos
			t.blocks.PushFront(b)
		}
		n := min(limit, vodBlockSize-len(b.data))
		b.data = append(b.data, p[:n]...)
		pos += int64(n)
		p = p[n:]
	}
}

// Copy under the lock so eviction can immediately recycle the backing array.
// On a miss, stop the upstream request just before the next cached interval.
func (t *vodCacheTransport) lookup(v *vodVersion, pos, end int64, p []byte) (int, int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current == v {
		for e := t.blocks.Front(); e != nil; e = e.Next() {
			b := e.Value.(*vodBlock)
			if b.start > pos {
				end = min(end, b.start-1)
				continue
			}
			if off := pos - b.start; off < int64(len(b.data)) {
				t.blocks.MoveToFront(e)
				return copy(p, b.data[off:]), pos - 1
			}
		}
	}
	return 0, end
}

func vodRequestKey(r *http.Request) ([32]byte, bool) {
	h := r.Header.Clone()
	for k := range h {
		if k != http.CanonicalHeaderKey(k) || strings.HasPrefix(k, "If-") {
			return [32]byte{}, false
		}
	}
	enc := h.Values("Accept-Encoding")
	if len(enc) > 1 || len(enc) == 1 && !strings.EqualFold(enc[0], "identity") ||
		h.Get("Cache-Control") != "" || h.Get("Pragma") != "" {
		return [32]byte{}, false
	}
	h.Del("Range")
	return sha256.Sum256([]byte(fmt.Sprintf("%q %#v", r.Host, h))), true
}

func vodResponseVersion(resp *http.Response, want relayRange, ranged bool, key [32]byte) *vodVersion {
	span, total, ok := relaySpan(resp)
	h := resp.Header
	if !ok || total <= 0 || (ranged && (resp.StatusCode != 206 || span != want.bounds(total))) ||
		(!ranged && (resp.StatusCode != 200 || !strings.EqualFold(h.Get("Accept-Ranges"), "bytes"))) ||
		len(h.Values("ETag")) > 1 || len(h.Values("Last-Modified")) > 1 ||
		len(h.Values("Set-Cookie")) != 0 || len(resp.Trailer) != 0 || h.Get("Content-MD5") != "" || h.Get("Digest") != "" {
		return nil
	}
	for _, s := range h.Values("Cache-Control") {
		s = strings.ToLower(s)
		if strings.Contains(s, "no-store") || strings.Contains(s, "no-cache") {
			return nil
		}
	}
	for _, s := range h.Values("Vary") {
		if strings.Contains(s, "*") || strings.Contains(strings.ToLower(s), "range") {
			return nil
		}
	}
	tag, modified := h.Get("ETag"), h.Get("Last-Modified")
	if tag != "" {
		if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' || strings.ContainsAny(tag[1:len(tag)-1], " \"\t\r\n") {
			return nil
		}
	} else if _, err := http.ParseTime(modified); err != nil {
		return nil
	}
	return &vodVersion{key, total, tag, modified, h.Clone()}
}

func (v *vodVersion) matches(other *vodVersion) bool {
	return v != nil && other != nil && v.key == other.key && v.total == other.total && v.tag == other.tag && v.modified == other.modified && v.header.Get("Content-Type") == other.header.Get("Content-Type")
}

func (t *vodCacheTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	want, valid := parseRelayRange(r.Header.Get("Range"))
	ranged := len(r.Header.Values("Range")) != 0
	if r.Method != "GET" || r.URL.String() != t.source || r.Body != nil || ranged && (!valid || len(r.Header.Values("Range")) != 1) {
		return t.base.RoundTrip(r)
	}
	key, ok := vodRequestKey(r)
	if !ok {
		return t.base.RoundTrip(r)
	}
	ctx, cancel := context.WithCancel(r.Context())
	stop := context.AfterFunc(t.life, cancel)
	release := func() { stop(); cancel() }
	if t.life.Err() != nil {
		release()
		return nil, t.life.Err()
	}
	if ctx.Err() != nil {
		release()
		return nil, ctx.Err()
	}
	req := r.Clone(ctx)
	t.mu.Lock()
	v := t.current
	t.mu.Unlock()
	if ranged && v != nil && v.key == key {
		span := want.bounds(v.total)
		if span.first <= span.last {
			_, gap := t.lookup(v, span.first, span.last, nil)
			if gap < span.last {
				body := &vodReader{t: t, v: v, req: req, pos: span.first, end: span.last, release: release}
				if gap < span.first || body.open(gap) == nil {
					h := v.header.Clone()
					size := span.last - span.first + 1
					h.Set("Content-Length", strconv.FormatInt(size, 10))
					h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", span.first, span.last, v.total))
					h.Set("Accept-Ranges", "bytes")
					return &http.Response{StatusCode: 206, Status: "206 Partial Content", Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1, Header: h, ContentLength: size, Body: body, Request: r}, nil
				}
			}
		}
	}
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		release()
		return nil, err
	}
	next := vodResponseVersion(resp, want, ranged, key)
	t.mu.Lock()
	if t.current.matches(next) {
		next = t.current
	} else if t.current == v && t.life.Err() == nil && (next != nil || v != nil && v.key == key) {
		t.reset(next)
	}
	t.mu.Unlock()
	span, _, _ := relaySpan(resp)
	resp.Body = &vodStream{ReadCloser: resp.Body, t: t, v: next, span: span, release: release}
	return resp, nil
}

type vodStream struct {
	io.ReadCloser
	t       *vodCacheTransport
	v       *vodVersion
	span    relayRange
	release func()
}

func (b *vodStream) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.v != nil && n > 0 {
		if int64(n) > b.span.last-b.span.first+1 {
			b.t.invalidate(b.v)
			b.v = nil
		} else {
			b.t.put(b.v, b.span.first, p[:n])
			b.span.first += int64(n)
		}
	}
	return n, err
}

func (t *vodCacheTransport) invalidate(v *vodVersion) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current == v {
		t.reset(nil)
	}
}

func (b *vodStream) Close() error {
	b.release()
	return b.ReadCloser.Close()
}

// A hybrid response owns at most one upstream gap at a time. Never hold
// the cache lock while waiting for a CDN or a slow player.
type vodReader struct {
	t              *vodCacheTransport
	v              *vodVersion
	req            *http.Request
	pos, end, last int64
	release        func()
	mu             sync.Mutex
	part           io.ReadCloser
	failed         error
}

func (b *vodReader) open(last int64) error {
	r := b.req.Clone(b.req.Context())
	r.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", b.pos, last))
	validator := b.v.tag
	if validator == "" {
		validator = b.v.modified
	}
	r.Header.Set("If-Range", validator)
	resp, err := b.t.base.RoundTrip(r)
	if err != nil {
		return err
	}
	if !b.v.matches(vodResponseVersion(resp, relayRange{b.pos, last}, true, b.v.key)) {
		resp.Body.Close()
		b.t.invalidate(b.v)
		return fmt.Errorf("mediarelay: inconsistent VOD range at %d", b.pos)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := r.Context().Err(); err != nil {
		resp.Body.Close()
		return err
	}
	b.part, b.last = resp.Body, last
	return nil
}

func (b *vodReader) closePart() error {
	b.mu.Lock()
	part := b.part
	b.part = nil
	b.mu.Unlock()
	if part != nil {
		return part.Close()
	}
	return nil
}

func (b *vodReader) Close() error {
	b.release()
	return b.closePart()
}

func (b *vodReader) Read(p []byte) (int, error) {
	if err := b.t.life.Err(); err != nil {
		return 0, err
	}
	if b.failed != nil {
		return 0, b.failed
	}
	if err := b.req.Context().Err(); err != nil {
		return 0, err
	}
	if b.pos > b.end {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p = p[:min(int64(len(p)), b.end-b.pos+1)]
	b.mu.Lock()
	part := b.part
	b.mu.Unlock()
	if part == nil {
		n, last := b.t.lookup(b.v, b.pos, b.end, p)
		if n > 0 {
			b.pos += int64(n)
			return n, nil
		}
		if err := b.open(last); err != nil {
			b.failed = err
			return 0, err
		}
		b.mu.Lock()
		part = b.part
		b.mu.Unlock()
		if part == nil {
			return 0, io.ErrClosedPipe
		}
	}
	n, err := part.Read(p[:min(int64(len(p)), b.last-b.pos+1)])
	if n > 0 {
		b.t.put(b.v, b.pos, p[:n])
		b.pos += int64(n)
	}
	if b.pos > b.last {
		b.closePart()
		if err == io.EOF {
			err = nil
		}
	} else if err == io.EOF {
		err = io.ErrUnexpectedEOF
	}
	b.failed = err
	return n, err
}
