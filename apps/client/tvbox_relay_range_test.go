package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mediarelay"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func probeRelay(t *testing.T, ctx context.Context, raw, requested string, transport updateRoundTrip) *httptest.ResponseRecorder {
	t.Helper()
	client := vodHTTP("", true)
	client.Transport = transport
	l := mediarelay.New(client, raw, map[string]string{"User-Agent": "GoTube fixture"}, cmsMediaURL)
	r := httptest.NewRequestWithContext(ctx, "GET", "http://localhost/stream", nil)
	if requested != "" {
		r.Header.Set("Range", requested)
	}
	w := httptest.NewRecorder()
	l.Serve(w, r, l.Root())
	return w
}

func TestTVBoxRelayInterruptedRange(t *testing.T) {
	for _, tc := range []struct {
		label, request, first, next, want string
		status                            int
	}{
		{"whole", "", "abcd", "bytes=4-9", "abcdefghij", 200},
		{"seek", "bytes=2-7", "cd", "bytes=4-7", "cdefgh", 206},
		{"tail", "bytes=-7", "d", "bytes=4-9", "defghij", 206},
	} {
		t.Run(tc.label, func(t *testing.T) {
			calls := 0
			w := probeRelay(t, t.Context(), "https://media.example/video.mkv", tc.request, func(r *http.Request) (*http.Response, error) {
				calls++
				if r.UserAgent() != "GoTube fixture" || r.Header.Get("Accept-Encoding") != "identity" {
					t.Fatal(r.Header)
				}
				var res *http.Response
				switch calls {
				case 1:
					if r.Header.Get("Range") != tc.request {
						t.Fatal(r.Header)
					}
					res = updateResponse(tc.status, tc.first)
					res.ContentLength = int64(len(tc.want))
					if tc.status == 206 {
						res.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/10", 4-len(tc.first), 3-len(tc.first)+len(tc.want)))
					}
				case 2:
					if r.Header.Get("Range") != tc.next || r.Header.Get("If-Range") != "\"movie\"" {
						t.Fatal(r.Header)
					}
					res = updateResponse(206, tc.want[len(tc.first):])
					res.Header.Set("Content-Range", "bytes "+strings.TrimPrefix(tc.next, "bytes=")+"/10")
				default:
					t.Fatal(calls)
				}
				res.Header.Set("ETag", "\"movie\"")
				return res, nil
			})
			if w.Code != tc.status || w.Body.String() != tc.want || calls != 2 {
				t.Fatal(w.Code, w.Body.String(), calls)
			}
		})
	}
}

func TestTVBoxRelayIgnoredRange(t *testing.T) {
	for _, tc := range []struct {
		requested, body, span string
		code                  int
	}{
		{"bytes=2-5", "cdef", "bytes 2-5/8", 206},
		{"bytes=-3", "fgh", "bytes 5-7/8", 206},
		{"bytes=8-", "", "bytes */8", 416},
	} {
		w := probeRelay(t, t.Context(), "https://cdn.example/file.mp4", tc.requested, func(*http.Request) (*http.Response, error) { return updateResponse(200, "abcdefgh"), nil })
		if w.Code != tc.code || w.Body.String() != tc.body || w.Header().Get("Content-Range") != tc.span {
			t.Fatal(tc, w.Body, w.Code, w.Header())
		}
	}
}

func TestTVBoxRelaySource(t *testing.T) {
	v := &libraryPlayback{media: "http://127.0.0.1:10000/temporary", remote: "https://cdn.example/movie.mkv?sig=1", headers: map[string]string{"Referer": "https://watch.example/"}}
	if got := vodRelaySource(v, v.media, false); got != v.remote {
		t.Fatal(got)
	}
	v.remote = "https://cdn.example/list.m3u8"
	if got := vodRelaySource(v, v.media, false); got != "" {
		t.Fatal("replaced Android HLS relay", got)
	}
	const variant = "https://cdn.example/variant.m3u8"
	if got := vodRelaySource(v, variant, true); got != variant {
		t.Fatal("lost selected quality", got)
	}
	v.remote = "https://192.168.1.1/private.mp4"
	if got := vodRelaySource(v, v.media, true); got != "" {
		t.Fatal(got)
	}
}

func TestTVBoxRelayRetryPolicy(t *testing.T) {
	calls := 0
	w := probeRelay(t, t.Context(), "https://cdn.example/file.mp4", "", func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return updateResponse(503, "try again"), nil
		case 2:
			res := updateResponse(206, "")
			res.Header.Set("Content-Length", "0")
			return res, nil
		}
		return updateResponse(200, "ok"), nil
	})
	if calls != 3 || w.Body.String() != "ok" {
		t.Fatal(calls, w.Body)
	}
	for _, status := range []int{401, 403, 404, 416} {
		calls = 0
		w = probeRelay(t, t.Context(), "https://cdn.example/file.mp4", "bytes=45-", func(r *http.Request) (*http.Response, error) {
			calls++
			res := updateResponse(status, "private")
			res.Header.Set("Content-Range", "bytes */23")
			return res, nil
		})
		if calls != 1 || w.Body.Len() != 0 || status == 416 && (w.Code != 416 || w.Header().Get("Content-Range") != "bytes */23") {
			t.Fatal(status, w.Code, calls, w.Body)
		}
	}
}

func TestTVBoxRelayRejectReplacement(t *testing.T) {
	for _, bad := range []string{"offset", "size", "etag", "ignored", "cancel"} {
		t.Run(bad, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			w := probeRelay(t, ctx, "https://cdn.example/video.mp4", "", func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					res := updateResponse(200, "ab")
					res.ContentLength = 5
					res.Header.Set("ETag", "\"a\"")
					if bad == "cancel" {
						cancel()
					}
					return res, nil
				}
				res := updateResponse(206, "XYZ")
				res.Header.Set("Content-Range", "bytes 2-4/5")
				res.Header.Set("ETag", "\"a\"")
				switch bad {
				case "offset":
					res.Header.Set("Content-Range", "bytes 1-3/5")
				case "size":
					res.Header.Set("Content-Range", "bytes 2-4/7")
				case "etag":
					res.Header.Set("ETag", "\"b\"")
				case "ignored":
					return updateResponse(200, "XXXXX"), nil
				}
				return res, nil
			})
			if strings.Contains(w.Body.String(), "X") || bad == "cancel" && calls != 1 || bad != "cancel" && calls != 2 {
				t.Fatal(w.Body, calls)
			}
		})
	}
}

func TestTVBoxRelayPlaylistProbe(t *testing.T) {
	const list = "#EXTM3U\n#EXT-X-KEY:METHOD=AES-128,URI=\"key\"\n#EXTINF:4,\nseg.ts\n"
	calls := 0
	w := probeRelay(t, t.Context(), "https://cdn.example/watch", "bytes=0-9", func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path == "/watch" {
			v := updateResponse(302, "")
			v.Header.Set("Location", "/dir/playlist")
			return v, nil
		}
		if r.Header.Get("Range") != "" {
			v := updateResponse(206, list[:10])
			v.Header.Set("Content-Range", fmt.Sprintf("bytes 0-9/%d", len(list)))
			return v, nil
		}
		v := updateResponse(200, list)
		v.Request = r
		return v, nil
	})
	if w.Code != 200 || calls != 4 || strings.Contains(w.Body.String(), "seg.ts") || strings.Contains(w.Body.String(), "\"key\"") {
		t.Fatal(calls, w.Body)
	}
	leaf := strings.Split(w.Body.String(), "\n")[3]
	_, encoded, _ := strings.Cut(leaf, ".")
	got, _ := base64.RawURLEncoding.DecodeString(encoded)
	if string(got) != "https://cdn.example/dir/seg.ts" {
		t.Fatal(got)
	}
}

func TestTVBoxRelayRefusesInvalidRequests(t *testing.T) {
	for _, value := range []string{"bytes=4-3", "bytes=-0", "bytes=0-1,3-4", "bad", "bytes=9223372036854775808-"} {
		w := probeRelay(t, t.Context(), "https://cdn.example/file.mp4", value, func(*http.Request) (*http.Response, error) { t.Fatal(value); return nil, io.EOF })
		if w.Code != 416 {
			t.Fatal(value, w.Code)
		}
	}
	for _, target := range []string{"https://elsewhere.example/dest", "https://127.0.0.1/dest", "http://cdn.example/dest"} {
		w := probeRelay(t, t.Context(), "https://cdn.example/file.mp4", "", func(r *http.Request) (*http.Response, error) {
			if r.URL.Path != "/file.mp4" {
				t.Fatal(target)
			}
			res := updateResponse(302, "")
			res.Header.Set("Location", target)
			return res, nil
		})
		if w.Code != 502 {
			t.Fatal(target, w.Code)
		}
	}
}
