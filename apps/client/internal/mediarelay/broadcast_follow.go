package mediarelay

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"time"
)

type liveSegmenter func(context.Context, io.Reader, func(init, data []byte, start, duration time.Duration, key, disc bool) error) error

type broadcastInput struct {
	ctx    context.Context
	cancel context.CancelFunc
	timer  *time.Timer
	resp   *http.Response
	reader *bufio.Reader
}

func (in *broadcastInput) close() {
	in.timer.Stop()
	in.cancel()
	if in.resp != nil {
		in.resp.Body.Close()
	}
}

var errChannelGone = errors.New("live source unavailable")

func (l *Route) connectBroadcast(life context.Context, timeout time.Duration) (*broadcastInput, error) {
	if !l.allowed(l.source) {
		return nil, errChannelGone
	}
	ctx, cancel := context.WithCancel(life)
	in := &broadcastInput{ctx: ctx, cancel: cancel, timer: time.AfterFunc(timeout, cancel)}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.source, nil)
	if err != nil {
		in.close()
		return nil, err
	}
	for k, v := range l.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := l.fetch(req, 0)
	if err != nil {
		in.close()
		return nil, err
	}
	in.resp = resp
	span, total, valid := relaySpan(resp)
	if !valid || span.first != 0 || span.last != total-1 {
		in.close()
		if resp.StatusCode >= 500 || resp.StatusCode == 408 || resp.StatusCode == 429 {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, errChannelGone
	}
	in.reader = bufio.NewReader(resp.Body)
	return in, nil
}

// A reconnect can start with the CDN's cached GOP. Keep only small fingerprints,
// independent of the playlist window. Source clocks can restart at zero, so a
// timestamp alone is not enough to identify a replay.
type broadcastKey struct {
	start  time.Duration
	digest [32]byte
}
type broadcastHistory struct {
	keys []broadcastKey
	last broadcastKey
	end  time.Duration
}

func broadcastFingerprint(start time.Duration, data []byte, fragmented bool) broadcastKey {
	// The moof's sequence number can start over even on a byte-identical replay.
	if fragmented {
		if i := bytes.Index(data, []byte("mdat")); i >= 0 {
			data = data[i+4:]
		}
	}
	// The TS mux assigns continuity counters per connection. A cached GOP
	// received on a fresh connection can differ only in those counters.
	if !fragmented && len(data) >= tsSize && data[0] == 0x47 {
		prefix := bytes.Clone(data[:min(len(data), tsSize*64)])
		for i := 3; i < len(prefix); i += tsSize {
			prefix[i] &= 0xf0
		}
		data = prefix
	}
	return broadcastKey{start, sha256.Sum256(data)}
}

func (h *broadcastHistory) replay(k broadcastKey) bool {
	for _, prev := range h.keys {
		if prev == k {
			return true
		}
	}
	return false
}

func (h *broadcastHistory) remember(k broadcastKey) {
	if len(h.keys) == 64 {
		h.keys = h.keys[1:]
	}
	h.keys = append(h.keys, k)
	h.last = k
}

// Keep the same local playlist, media sequence and decoder entry point over
// transient failures. Only the reader changes. The outer player can still
// rotate lines after a permanent refusal or a bounded period without progress.
func (b *broadcast) follow(life context.Context, l *Route, in *broadcastInput, segment liveSegmenter) {
	defer b.finish()
	var history broadcastHistory
	var deadline time.Time
	for {
		moved, matched := false, false
		_ = segment(in.ctx, in.reader, func(init, data []byte, start, d time.Duration, key, disc bool) error {
			if err := in.ctx.Err(); err != nil {
				return err
			}
			var k broadcastKey
			if key {
				k = broadcastFingerprint(start, data, len(init) > 0)
				if !moved && history.replay(k) {
					matched = k == history.last
					return nil
				}
				if !moved && !deadline.IsZero() {
					disc = true
				}
			} else if !moved {
				// Short FLV fragments can continue the previous GOP only
				// after observing its exact keyframe and next decode time.
				if !matched || start != history.end || disc {
					return nil
				}
			}
			if err := b.push(broadcastSegment{init: init, data: data, key: key, duration: d, discontinuity: disc}); err != nil {
				return err
			}
			moved = true
			if key {
				history.remember(k)
			}
			history.end = start + d
			in.timer.Reset(15 * time.Second)
			return nil
		})
		in.close()
		if life.Err() != nil {
			return
		}
		if moved {
			deadline = time.Now().Add(12 * time.Second)
		} else if deadline.IsZero() {
			return
		}
		for failures := 0; ; failures++ {
			if failures >= 5 || time.Until(deadline) <= 0 {
				return
			}
			wait := time.Duration(failures) * time.Second
			if failures == 0 && !moved {
				wait = 750 * time.Millisecond
			}
			if wait > 0 {
				if wait >= time.Until(deadline) {
					return
				}
				select {
				case <-life.Done():
					return
				case <-time.After(wait):
				}
			}
			remaining := time.Until(deadline)
			if remaining <= 0 {
				return
			}
			next, err := l.connectBroadcast(life, remaining)
			if err == nil {
				in = next
				break
			}
			if life.Err() != nil || errors.Is(err, errChannelGone) {
				return
			}
		}
	}
}
