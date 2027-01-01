package media

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

// Stream serves only the generated playlist, init fragment and numbered
// media fragments for a single file. No network address is accepted from a request.
type Stream struct {
	URL       string
	HEVC      bool // The selected MKV video track is HEVC.
	Audio     []AudioTrack
	Active    uint64
	Subtitles []SubtitleTrack
	plan      *mkvPlan
}

func (s *Stream) Caption(track uint64, at time.Duration) string { return s.plan.subtitleAt(track, at) }

// SubtitlePicture returns the current immutable PGS frame, time to the next
// change and whether to poll again even when playback is paused.
func (s *Stream) SubtitlePicture(track uint64, at time.Duration) (*SubtitlePicture, time.Duration, bool) {
	if s.plan == nil || s.plan.pgs == nil || at < 0 {
		return nil, 0, false
	}
	return s.plan.pgs.at(track, at)
}

func Open(ctx context.Context, client *http.Client, source string, audio uint64) (*Stream, error) {
	probe, cancel := context.WithTimeout(ctx, 9*time.Second)
	defer cancel()
	const size = 512 << 10
	req, err := http.NewRequestWithContext(probe, "GET", source, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", size-1))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var last, total int64
	if n, e := fmt.Sscanf(resp.Header.Get("Content-Range"), "bytes 0-%d/%d", &last, &total); resp.StatusCode != 206 || e != nil || n != 2 || last != min(size, total)-1 || total <= 0 || total > 1<<42 {
		return nil, errors.New("invalid MKV content range")
	}
	head, err := io.ReadAll(io.LimitReader(resp.Body, size+1))
	if err != nil || int64(len(head)) != last+1 {
		return nil, errors.New("short MKV header")
	}
	plan, err := newMKVPlanWithAudio(probe, ctx, client, source, nil, head, total, audio)
	if err != nil {
		return nil, err
	}
	base, err := ServeLocal(ctx, client, "mkv", func(w http.ResponseWriter, r *http.Request, leaf string) {
		plan.serve(r.Context(), w, r, leaf)
	})
	if err != nil {
		return nil, err
	}
	stream := &Stream{URL: base + "stream.m3u8", HEVC: plan.video.codecID == "V_MPEGH/ISO/HEVC", plan: plan}
	stream.Audio, stream.Active, stream.Subtitles = plan.trackInfo()
	return stream, nil
}

// ServeLocal limits a playback route to the local player and its view lifetime.
func ServeLocal(ctx context.Context, client *http.Client, kind string, handle func(http.ResponseWriter, *http.Request, string)) (string, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	host := listener.Addr().String()
	root := "/gotube-" + kind + "/" + rand.Text() + "/"
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || !strings.HasPrefix(r.URL.Path, root) || r.URL.RawQuery != "" ||
			(r.Method != "GET" && r.Method != "HEAD" && r.Method != "OPTIONS") {
			http.NotFound(w, r)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" {
			if origin != "http://mygo.localhost" && origin != "https://mygo.localhost" && origin != "mygo://localhost" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Headers", "Range")
			w.Header().Set("Access-Control-Allow-Methods", "GET, HEAD, OPTIONS")
			w.Header().Set("Access-Control-Expose-Headers", "Content-Range, Accept-Ranges")
		}
		if r.Method == "OPTIONS" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		handle(w, r, strings.TrimPrefix(r.URL.Path, root))
	})
	server := &http.Server{Handler: serve, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	go func() { _ = server.Serve(listener) }()
	go func() { <-ctx.Done(); _ = server.Close(); client.CloseIdleConnections() }()
	return "http://" + host + root, nil
}
