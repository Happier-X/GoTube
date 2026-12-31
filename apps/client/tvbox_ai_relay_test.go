package main

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSubtitleRelayBounds(t *testing.T) {
	url := "http://127.0.0.1:12345/gotube-live/" + rand.Text() + "/stream"
	for _, bad := range []string{url + ".m3u8", url + "?k=secret", url + "#hash",
		strings.Replace(url, "127.0.0.1", "public.example", 1), strings.Replace(url, "/gotube-live/", "/other/", 1)} {
		if subtitleRelayURL(bad) {
			t.Error("unexpected relay target")
		}
	}
	r := subtitleRelay{url: url}
	r.call = func(_ context.Context, relay string, start int64, frames int) (subtitleChunk, error) {
		if relay != url || start != 4500000 || frames != 176000 {
			t.Fatal("unexpected extraction request", start, frames)
		}
		return subtitleChunk{PCM: []byte{0, 128, 255, 127, 255, 255}, EOF: true}, nil
	}
	chunk, err := r.Read(t.Context(), 4500*time.Millisecond, 11*time.Second)
	if !errors.Is(err, io.EOF) || !slices.Equal(chunk.Samples, []int16{-32768, 32767, -1}) || chunk.End-chunk.Start != 187500*time.Nanosecond {
		t.Fatal(chunk, err)
	}
	for _, invalid := range []subtitleChunk{{PCM: []byte{0}, EOF: true}, {PCM: []byte{1, 2}}, {PCM: make([]byte, 36), EOF: true}} {
		r.call = func(context.Context, string, int64, int) (subtitleChunk, error) { return invalid, nil }
		if _, err := r.Read(t.Context(), 0, time.Millisecond); err == nil || errors.Is(err, io.EOF) {
			t.Fatal("malformed native response accepted")
		}
	}
}

func TestSubtitleRelayStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := subtitleRelay{url: "http://127.0.0.1:12345/gotube-live/" + rand.Text() + "/stream"}
	calls := 0
	r.call = func(context.Context, string, int64, int) (subtitleChunk, error) {
		calls++
		cancel()
		return subtitleChunk{PCM: []byte{1, 2}, EOF: true}, nil
	}
	for range 2 {
		chunk, err := r.Read(ctx, 0, time.Second)
		if !errors.Is(err, context.Canceled) || len(chunk.Samples) != 0 {
			t.Fatal("returned audio after stop")
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}
