package mediarelay

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestBroadcastWindow(t *testing.T) {
	b := &broadcast{ready: make(chan struct{})}
	for i := 0; i < broadcastWindow+2; i++ {
		if err := b.push(broadcastSegment{data: []byte{0x47, byte(i)}, duration: 2600 * time.Millisecond, key: true, discontinuity: i == 0 || i == 3}); err != nil {
			t.Fatal(err)
		}
	}
	get := func(leaf string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/", nil)
		r.Header.Set("Range", "bytes=1-1")
		b.serve(w, r, leaf)
		return w
	}
	list := get(broadcastRoot).Body.String()
	for _, want := range []string{"#EXT-X-TARGETDURATION:3\n", "#EXT-X-MEDIA-SEQUENCE:2\n", "#EXT-X-DISCONTINUITY-SEQUENCE:1\n", "live-2.ts\n#EXT-X-DISCONTINUITY\n"} {
		if !strings.Contains(list, want) {
			t.Fatal(list)
		}
	}
	if strings.Count(list, "#EXTINF:") != broadcastWindow || get("live-0.ts").Code != 404 || get("../live-2.ts").Code != 404 {
		t.Fatal(list)
	}
	if w := get("live-2.ts"); w.Code != 206 || w.Body.String() != "\x02" {
		t.Fatal(w)
	}
	b.finish()
	if b.push(broadcastSegment{data: []byte{1}, duration: time.Second, key: true}) == nil || !strings.HasSuffix(get(broadcastRoot).Body.String(), "#EXT-X-ENDLIST\n") {
		t.Fatal("closed playlist")
	}
}

func TestBroadcastCancel(t *testing.T) {
	stopped := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(flvTestInput())
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		close(stopped)
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	root, serve, err := New(srv.Client(), srv.URL, nil, func(s string) bool { return s == srv.URL }).OpenBroadcast(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("upstream still running")
	}
	w := httptest.NewRecorder()
	timeout, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	serve(w, httptest.NewRequestWithContext(timeout, "GET", "/", nil), root)
	if w.Code != 502 {
		t.Fatal(w.Code)
	}
}

func TestBroadcastPlaylist(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "#EXTM3U\n#EXTINF:2,\np%d.ts\n", count.Add(1))
	}))
	defer srv.Close()
	route := New(srv.Client(), srv.URL+"/live", nil, func(s string) bool { return strings.HasPrefix(s, srv.URL+"/") })
	root, serve, err := route.OpenBroadcast(t.Context())
	if err != nil || root != broadcastRoot {
		t.Fatal(root, err)
	}
	for i := 1; i <= 2; i++ {
		w := httptest.NewRecorder()
		serve(w, httptest.NewRequest("GET", "/", nil), root)
		lines := strings.Fields(w.Body.String())
		if len(lines) != 3 || route.target(lines[2]) != fmt.Sprintf("%s/p%d.ts", srv.URL, i) {
			t.Fatal(lines)
		}
	}
}
