package mediarelay

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

type broadcastRoundTrip func(*http.Request) (*http.Response, error)

func (f broadcastRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBroadcastRetryBudget(t *testing.T) {
	for _, status := range []int{200, 503} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				calls := 0
				client := &http.Client{Transport: broadcastRoundTrip(func(r *http.Request) (*http.Response, error) {
					calls++
					code := 200
					if calls > 1 {
						code = status
					}
					return &http.Response{StatusCode: code, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader("data")), ContentLength: 4}, nil
				})}
				l := New(client, "https://example.net/live", nil, func(string) bool { return true })
				ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
				defer cancel()
				in, err := l.connectBroadcast(ctx, time.Second)
				if err != nil {
					t.Fatal(err)
				}
				b := &broadcast{ready: make(chan struct{})}
				before := time.Now()
				b.follow(ctx, l, in, func(ctx context.Context, r io.Reader, emit func([]byte, []byte, time.Duration, time.Duration, bool, bool) error) error {
					init := []byte("init")
					if err := emit(init, []byte("key"), 0, 400*time.Millisecond, true, false); err != nil {
						return err
					}
					if calls > 1 {
						return emit(init, []byte("delta"), 400*time.Millisecond, 400*time.Millisecond, false, false)
					}
					return nil
				})
				expected := 1
				if status == 200 {
					expected = 2
				}
				if !b.ended || len(b.parts) != expected || b.parts[expected-1].discontinuity || ctx.Err() != nil || time.Since(before) < time.Second || calls < 2 || calls > 20 {
					t.Fatal(calls, time.Since(before), b.parts)
				}
			})
		})
	}
}

func broadcastGet(b *broadcast, leaf string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	b.serve(w, httptest.NewRequest(http.MethodGet, "/", nil), leaf)
	return w
}

func TestBroadcastMaps(t *testing.T) {
	b := &broadcast{ready: make(chan struct{})}
	for i := 0; i < 21; i++ {
		header := "first"
		if i >= 15 {
			header = "second"
		}
		if err := b.push(broadcastSegment{data: []byte{byte(i)}, init: []byte(header), key: i%5 == 0, duration: 400 * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
	}
	list := broadcastGet(b, broadcastRoot).Body.String()
	for _, want := range []string{"#EXT-X-VERSION:7\n", "#EXT-X-TARGETDURATION:1\n", "#EXT-X-MEDIA-SEQUENCE:5\n", "init-0.mp4\"\n#EXTINF:0.400000,\nlive-5.m4s", "#EXT-X-DISCONTINUITY\n#EXT-X-MAP:URI=\"init-15.mp4\""} {
		if !strings.Contains(list, want) {
			t.Fatal(list)
		}
	}
	if b.size != 16+len("firstsecond") || broadcastGet(b, "live-5.ts").Code != 404 || broadcastGet(b, "live-4.m4s").Code != 404 {
		t.Fatal("bad window", b.size)
	}
	if w := broadcastGet(b, "init-0.mp4"); w.Body.String() != "first" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatal(w)
	}
	if w := broadcastGet(b, "live-15.m4s"); w.Body.String() != "\x0f" || w.Header().Get("Content-Type") != "video/mp4" {
		t.Fatal(w)
	}
	for i := 21; i < 29; i++ {
		if err := b.push(broadcastSegment{data: []byte{byte(i)}, init: []byte("second"), key: i%5 == 0, duration: 400 * time.Millisecond}); err != nil {
			t.Fatal(err)
		}
	}
	if broadcastGet(b, "init-0.mp4").Code != 404 || b.size != 14+len("second") {
		t.Fatal("stale map", b.size)
	}
}

func TestBroadcastStartAndFallback(t *testing.T) {
	b := &broadcast{ready: make(chan struct{}), priming: true}
	for i := 0; i < 15; i++ {
		if err := b.push(broadcastSegment{data: []byte{byte(i)}, init: []byte("init"), duration: 400 * time.Millisecond, key: i%5 == 0}); err != nil {
			t.Fatal(err)
		}
	}
	b.latest = time.Now().Add(-time.Second)
	first := broadcastGet(b, broadcastRoot).Body.String()
	if !strings.Contains(first, "#EXT-X-MEDIA-SEQUENCE:5\n") || !strings.Contains(first, "init-0.mp4") {
		t.Fatal(first)
	}
	if err := b.push(broadcastSegment{data: []byte{0x47}, key: true, duration: 2 * time.Second}); err != nil {
		t.Fatal(err)
	}
	last := broadcastGet(b, broadcastRoot).Body.String()
	if b.size != 1 || strings.Contains(last, "EXT-X-MAP") || !strings.Contains(last, "live-15.ts") || !strings.Contains(last, "#EXT-X-DISCONTINUITY\n") {
		t.Fatal(last, b.size)
	}
}

func TestBroadcastCachedGOP(t *testing.T) {
	p := tsTestPacket(257, true, []byte("same frame"))
	first := broadcastFingerprint(time.Second, p, false)
	p[3]++
	if first != broadcastFingerprint(time.Second, p, false) {
		t.Fatal("TS continuity counter treated as new content")
	}
	if first == broadcastFingerprint(2*time.Second, p, false) {
		t.Fatal("new timeline lost")
	}
	if broadcastFingerprint(0, []byte("a-moof-mdat-frame"), true) != broadcastFingerprint(0, []byte("b-moof-mdat-frame"), true) {
		t.Fatal("fragment counter treated as new content")
	}
}

func TestBroadcastRetry(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") != "https://example.net/" || r.Header.Get("Range") != "" {
			t.Error("lost request policy")
		}
		switch calls.Add(1) {
		case 1:
			io.WriteString(w, "ab")
		case 2:
			io.WriteString(w, "ab")
		case 3:
			io.WriteString(w, "bc")
		case 4:
			io.WriteString(w, "d")
		default:
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	l := New(srv.Client(), srv.URL, map[string]string{"Referer": "https://example.net/"}, func(s string) bool { return s == srv.URL })
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	in, err := l.connectBroadcast(ctx, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	b := &broadcast{ready: make(chan struct{})}
	b.follow(ctx, l, in, func(ctx context.Context, r io.Reader, emit func([]byte, []byte, time.Duration, time.Duration, bool, bool) error) error {
		v, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		for _, x := range v {
			// Same clock, different content is a restart, identical content a replay.
			if err := emit(nil, []byte{x}, 0, time.Second, true, false); err != nil {
				return err
			}
		}
		return io.EOF
	})
	list := broadcastGet(b, broadcastRoot).Body.String()
	if calls.Load() != 5 || strings.Count(list, "#EXTINF:") != 4 || strings.Count(list, "#EXT-X-DISCONTINUITY\n") != 2 || !strings.Contains(list, "#EXT-X-ENDLIST") {
		t.Fatal(calls.Load(), list)
	}
	for i, p := range b.parts {
		if len(p.data) != 1 || p.data[0] != 'a'+byte(i) {
			t.Fatal(b.parts)
		}
	}
}

func TestBroadcastCancelReconnect(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	retry := make(chan struct{})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			io.WriteString(w, "ok")
			return
		}
		close(retry)
		<-r.Context().Done()
	}))
	defer srv.Close()
	defer cancel()
	l := New(srv.Client(), srv.URL, nil, func(s string) bool { return s == srv.URL })
	in, err := l.connectBroadcast(ctx, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	b := &broadcast{ready: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.follow(ctx, l, in, func(ctx context.Context, r io.Reader, emit func([]byte, []byte, time.Duration, time.Duration, bool, bool) error) error {
			return emit(nil, []byte{1}, 0, time.Second, true, false)
		})
	}()
	select {
	case <-retry:
	case <-time.After(2 * time.Second):
		t.Fatal("no retry")
	}
	if strings.Contains(broadcastGet(b, broadcastRoot).Body.String(), "ENDLIST") {
		t.Fatal("playlist closed during retry")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reconnect survived playback")
	}
}
