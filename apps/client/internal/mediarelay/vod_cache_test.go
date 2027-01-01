package mediarelay

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const vodSample = "0123456789abcdef"

func vodGet(t *testing.T, c *http.Client, url, rg string, h http.Header) *http.Response {
	t.Helper()
	r, _ := http.NewRequest("GET", url, nil)
	for k, v := range h {
		r.Header[k] = v
	}
	if rg != "" {
		r.Header.Set("Range", "bytes="+rg)
	}
	resp, err := c.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func vodRead(t *testing.T, resp *http.Response, want string) {
	t.Helper()
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || string(data) != want || resp.ContentLength != int64(len(want)) {
		t.Fatalf("read %q length %d err %v", data, resp.ContentLength, err)
	}
}

func TestCachedVODMedia3AndHoles(t *testing.T) {
	var mu sync.Mutex
	var ranges []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range")+":"+r.Header.Get("If-Range"))
		mu.Unlock()
		w.Header().Set("ETag", `"v1"`)
		w.Header().Set("Content-Type", "video/x-flv")
		http.ServeContent(w, r, "movie.flv", time.Time{}, strings.NewReader(vodSample))
	}))
	defer s.Close()
	base := s.Client()
	orig := base.Transport
	c := CachedVODClient(t.Context(), base, s.URL)
	if c == base || base.Transport != orig {
		t.Fatal("modified client")
	}
	resp := vodGet(t, c, s.URL, "", nil)
	if resp.StatusCode != 200 {
		t.Fatal(resp.Status)
	}
	if _, err := io.CopyN(io.Discard, resp.Body, 5); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	vodRead(t, vodGet(t, c, s.URL, "1-3", nil), "123")
	vodRead(t, vodGet(t, c, s.URL, "9-11", nil), "9ab")
	resp = vodGet(t, c, s.URL, "2-", nil)
	if resp.Header.Get("Content-Range") != "bytes 2-15/16" || resp.Header.Get("Content-Type") != "video/x-flv" {
		t.Fatal(resp.Header)
	}
	vodRead(t, resp, vodSample[2:])
	vodRead(t, vodGet(t, c, s.URL, "-3", nil), "def")
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			req, _ := http.NewRequest("GET", s.URL, nil)
			req.Header.Set("Range", "bytes=0-99")
			resp, err := c.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			p, err := io.ReadAll(resp.Body)
			if err != nil || string(p) != vodSample {
				t.Error(string(p), err)
			}
			resp.Body.Close()
		})
	}
	wg.Wait()
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(ranges, ","); got != `:,bytes=9-11:,bytes=5-8:"v1",bytes=12-15:"v1"` {
		t.Fatal(got)
	}
}

func TestCachedVODChange(t *testing.T) {
	for _, change := range []string{"tag", "size", "modified"} {
		t.Run(change, func(t *testing.T) {
			var changed atomic.Bool
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				tag, data, modified := `"a"`, vodSample, time.Unix(123, 0)
				if change == "modified" {
					tag = ""
				}
				if changed.Load() {
					data = strings.Repeat("x", 16)
					switch change {
					case "tag":
						tag = `"b"`
					case "size":
						data += "!"
					case "modified":
						modified = time.Unix(456, 0)
					}
				}
				w.Header().Set("ETag", tag)
				r.Header.Del("If-Range") // Origin ignores conditions.
				http.ServeContent(w, r, "movie", modified, strings.NewReader(data))
			}))
			defer s.Close()
			c := CachedVODClient(t.Context(), s.Client(), s.URL)
			vodRead(t, vodGet(t, c, s.URL, "0-3", nil), "0123")
			changed.Store(true)
			resp := vodGet(t, c, s.URL, "1-", nil)
			data, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err == nil || string(data) != "123" {
				t.Fatalf("mixed %q %v", data, err)
			}
			vodRead(t, vodGet(t, c, s.URL, "0-3", nil), "xxxx")
		})
	}
}

func TestCachedVODIsolation(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("ETag", `"same"`)
		http.ServeContent(w, r, "video", time.Time{}, strings.NewReader(r.Header.Get("Authorization")+vodSample))
	}))
	defer s.Close()
	c := CachedVODClient(t.Context(), s.Client(), s.URL)
	for _, user := range []string{"A", "A", "B", "B"} {
		vodRead(t, vodGet(t, c, s.URL, "0-1", http.Header{"Authorization": {user}}), user+"0")
	}
	for range 2 {
		vodRead(t, vodGet(t, c, s.URL+"?other", "0-1", nil), "01")
		vodRead(t, vodGet(t, c, s.URL, "0-1", http.Header{"Accept-Encoding": {"gzip"}}), "01")
		vodRead(t, vodGet(t, c, s.URL, "0-1", http.Header{"If-Range": {`"same"`}}), "01")
	}
	if calls.Load() != 8 {
		t.Fatal(calls.Load())
	}
}

func TestCachedVODBypass(t *testing.T) {
	for _, mode := range []string{"200", "encoding", "bad span", "unknown", "weak", "no-store", "missing"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				h := w.Header()
				h.Set("ETag", `"a"`)
				h.Set("Content-Range", "bytes 0-1/16")
				switch mode {
				case "200":
					h.Del("Content-Range")
					io.WriteString(w, vodSample)
					return
				case "encoding":
					h.Set("Content-Encoding", "gzip")
				case "bad span":
					h.Set("Content-Range", "bytes 1-2/16")
				case "unknown":
					h.Set("Content-Range", "bytes 0-1/*")
				case "weak":
					h.Set("ETag", `W/"a"`)
				case "no-store":
					h.Set("Cache-Control", "no-store")
				case "missing":
					h.Del("ETag")
				}
				w.WriteHeader(206)
				io.WriteString(w, "01")
			}))
			defer s.Close()
			c := CachedVODClient(t.Context(), s.Client(), s.URL)
			for range 2 {
				want := "01"
				if mode == "200" {
					want = vodSample
				}
				vodRead(t, vodGet(t, c, s.URL, "0-1", nil), want)
			}
			if calls.Load() != 2 {
				t.Fatal(calls.Load())
			}
		})
	}
}

func TestCachedVODCancel(t *testing.T) {
	life, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer s.Close()
	c := CachedVODClient(life, s.Client(), s.URL)
	go func() { <-started; cancel() }()
	req, _ := http.NewRequest("GET", s.URL, nil)
	req.Header.Set("Range", "bytes=0-")
	if _, err := c.Do(req); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestCachedVODLRU(t *testing.T) {
	v := &vodVersion{}
	c := &vodCacheTransport{life: t.Context(), current: v}
	block := make([]byte, vodBlockSize)
	for i := range vodBlockCount {
		c.put(v, int64(i*vodBlockSize), block)
	}
	c.lookup(v, 0, 0, nil)
	c.put(v, vodBlockCount*vodBlockSize, block)
	for i, want := range []int{1, 0, 1} {
		pos := int64(i * vodBlockSize)
		if n, _ := c.lookup(v, pos, pos, block[:1]); n != want || c.blocks.Len() != vodBlockCount {
			t.Fatal(i, n, c.blocks.Len())
		}
	}
}

func TestCachedVODLeadingGapAndCancel(t *testing.T) {
	var calls atomic.Int32
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("ETag", `"stable"`)
		http.ServeContent(w, r, "video", time.Time{}, strings.NewReader(vodSample))
	}))
	defer s.Close()
	life, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := CachedVODClient(life, s.Client(), s.URL)
	vodRead(t, vodGet(t, c, s.URL, "4-", nil), vodSample[4:])
	vodRead(t, vodGet(t, c, s.URL, "0-", nil), vodSample)
	ctx, stop := context.WithCancel(life)
	req, _ := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	req.Header.Set("Range", "bytes=2-")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if _, err = resp.Body.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	resp.Body.Close()
	resp = vodGet(t, c, s.URL, "1-", nil)
	cancel()
	if _, err = resp.Body.Read(make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	resp.Body.Close()
	if calls.Load() != 2 {
		t.Fatal(calls.Load())
	}
}
