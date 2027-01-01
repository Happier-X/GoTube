// Adapted from MyDouyin internal/media/proxy.go (Apache-2.0). See internal/mytv/NOTICE.
package mediarelay

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const (
	relayRetryDelay   = 300 * time.Millisecond
	relayResumeWindow = 4 << 20
	relayMaxDrops     = 3
)

// A single inclusive byte range. Negative bounds stand for suffix/open end.
type relayRange struct{ first, last int64 }

func parseRelayRange(value string) (relayRange, bool) {
	var span = relayRange{-1, -1}
	unit, spec, ok := strings.Cut(value, "=")
	if !ok || !strings.EqualFold(unit, "bytes") {
		return span, false
	}
	left, right, ok := strings.Cut(spec, "-")
	if !ok || left == "" && right == "" {
		return span, false
	}
	parse := func(s string) (int64, bool) {
		if s == "" {
			return -1, true
		}
		n, err := strconv.ParseUint(s, 10, 63)
		return int64(n), err == nil
	}
	if span.first, ok = parse(left); !ok {
		return span, false
	}
	if span.last, ok = parse(right); !ok {
		return span, false
	}
	return span, (span.first >= 0 && (span.last < 0 || span.last >= span.first)) || (span.first < 0 && span.last > 0)
}

func (s relayRange) bounds(size int64) relayRange {
	if s.first < 0 {
		return relayRange{max(0, size-s.last), size - 1}
	}
	if s.last < 0 || s.last >= size {
		s.last = size - 1
	}
	return s
}

// Never append bytes from a different offset, changed file, or encoded response.
func relaySpan(resp *http.Response) (relayRange, int64, bool) {
	if resp.Uncompressed || strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "multipart/") {
		return relayRange{}, 0, false
	}
	for _, enc := range resp.Header.Values("Content-Encoding") {
		if !strings.EqualFold(enc, "identity") {
			return relayRange{}, 0, false
		}
	}
	if resp.StatusCode == http.StatusOK {
		return relayRange{0, resp.ContentLength - 1}, resp.ContentLength, len(resp.Header.Values("Content-Range")) == 0
	}
	if resp.StatusCode != http.StatusPartialContent || len(resp.Header.Values("Content-Range")) != 1 {
		return relayRange{}, 0, false
	}
	spec, total, ok := strings.Cut(resp.Header.Get("Content-Range"), "/")
	if !ok || !strings.HasPrefix(strings.ToLower(spec), "bytes ") {
		return relayRange{}, 0, false
	}
	s, ok := parseRelayRange("bytes=" + spec[6:])
	if !ok || s.first < 0 || s.last < 0 {
		return relayRange{}, 0, false
	}
	n, err := strconv.ParseUint(total, 10, 63)
	if err != nil || s.last >= int64(n) || resp.ContentLength > 0 && resp.ContentLength != s.last-s.first+1 {
		return relayRange{}, 0, false
	}
	return s, int64(n), true
}

func waitRelay(ctx context.Context) bool {
	timer := time.NewTimer(relayRetryDelay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return ctx.Err() == nil
	}
}

// The media client has no overall timeout. Bound each blocked read, but
// never count time spent paused or writing to a slow player as an outage.
type idleBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *idleBody) Read(p []byte) (int, error) {
	deadline := time.AfterFunc(15*time.Second, b.cancel)
	n, err := b.ReadCloser.Read(p)
	deadline.Stop()
	return n, err
}
func (b *idleBody) Close() error { b.cancel(); return b.ReadCloser.Close() }

// Do not retry login, policy or permission failures.
func (l *Route) fetch(req *http.Request, retries int) (*http.Response, error) {
	for {
		ctx, cancel := context.WithCancel(req.Context())
		resp, err := l.client.Do(req.Clone(ctx))
		if err == nil {
			empty := req.Method == http.MethodGet && (resp.StatusCode == 200 || resp.StatusCode == 206) && resp.Header.Get("Content-Length") == "0"
			if !empty && resp.StatusCode != 502 && resp.StatusCode != 503 && resp.StatusCode != 504 {
				resp.Body = &idleBody{resp.Body, cancel}
				return resp, nil
			}
			resp.Body.Close()
			err = io.ErrUnexpectedEOF
		}
		cancel()
		if retries == 0 || !waitRelay(req.Context()) {
			return nil, err
		}
		retries--
	}
}

type relayWriter struct {
	io.Writer
	failed bool
}

func (w *relayWriter) Write(p []byte) (int, error) {
	n, err := w.Writer.Write(p)
	w.failed = err != nil || n != len(p)
	return n, err
}

// Resume an interrupted response behind the same player request. A seek or
// closing the player cancels the old transfer, including any pending retries.
func (l *Route) copyRange(out io.Writer, req *http.Request, resp *http.Response, body io.Reader, span relayRange, total int64) {
	w := &relayWriter{Writer: out}
	field := "ETag"
	if !strings.HasPrefix(resp.Header.Get(field), "\"") {
		field = "Last-Modified"
	}
	tag := resp.Header.Get(field)
	pos, end := span.first, span.last
	drops := 0
	for pos <= end && req.Context().Err() == nil {
		if body != nil {
			n, err := io.CopyN(w, body, span.last-pos+1)
			pos += n
			resp.Body.Close()
			if pos > end || w.failed || req.Context().Err() != nil {
				return
			}
			body = nil
			if err != nil {
				drops++
			}
		} else {
			drops++
		}
		if drops > relayMaxDrops || pos <= span.last && !waitRelay(req.Context()) {
			return
		}
		next := req.Clone(req.Context())
		last := pos + min(end-pos, relayResumeWindow-1)
		next.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", pos, last))
		if tag != "" {
			next.Header.Set("If-Range", tag)
		}
		part, err := l.fetch(next, 0)
		if err != nil {
			continue
		}
		got, size, ok := relaySpan(part)
		if !ok || tag != "" && part.Header.Get(field) != tag || size != total || part.StatusCode != 206 || got.first != pos || got.last > last {
			part.Body.Close()
			return
		}
		span, resp, body = got, part, part.Body
	}
	if body != nil {
		resp.Body.Close()
	}
}
