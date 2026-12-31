package aisub

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
)

type translationTransport func(*http.Request) (*http.Response, error)

func (f translationTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestFreeTranslationFallback(t *testing.T) {
	if !(Config{}).IsZero() || (Config{}).Normalized().TranslateMode != TranslateOff {
		t.Fatal("translation must be opt-in")
	}
	var hosts []string
	c := freeClient{transCache: map[string]string{}, http: &http.Client{Transport: translationTransport(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Hostname())
		status, body := 429, ""
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("unexpected credentials")
		}
		if r.URL.Hostname() == "api.mymemory.translated.net" {
			status, body = 200, `{"responseData":{"translatedText":"你好"}}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	for range 2 {
		out, e := c.lines(t.Context(), []string{"Hello", "Hello", "你好"}, "en", "zh-CN")
		if e != nil || !slices.Equal(out, []string{"你好", "你好", ""}) {
			t.Fatal(out, e)
		}
	}
	if !slices.Equal(hosts, []string{"clients5.google.com", "translate.googleapis.com", "api.mymemory.translated.net"}) {
		t.Fatal(hosts)
	}
}

type sampleAudio struct{}

func (sampleAudio) Close() {}
func (sampleAudio) Read(_ context.Context, start, _ time.Duration) (media.SubtitlePCM, error) {
	samples := make([]int16, media.SubtitleSampleRate)
	for i := range samples {
		samples[i] = int16(i%100*200 - 10000)
	}
	return media.SubtitlePCM{Start: start, End: start + time.Second, Samples: samples}, io.EOF
}
func TestSessionTranscribesAtPlayhead(t *testing.T) {
	engine := subtitleEngine{openAudio: func(context.Context, StreamSource) (subtitleAudio, error) { return sampleAudio{}, nil }}
	updates := make(chan struct{}, 8)
	client := &http.Client{Transport: translationTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/audio/transcriptions" || !strings.Contains(r.Header.Get("Content-Type"), "multipart/form-data") {
			t.Error("unexpected audio request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"language":"en","text":"Hello","segments":[{"start":0.1,"end":0.8,"text":"Hello"}]}`))}, nil
	})}
	session, err := engine.Start(t.Context(), Config{BaseURL: "https://speech.example/v1", Model: "whisper-1"}, StreamSource{Client: client}, func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	session.UpdatePlayhead(20*time.Second, false)
	timeout := time.After(3 * time.Second)
	for {
		select {
		case <-updates:
			st, cue, ok := session.Snapshot(20500 * time.Millisecond)
			if st.Kind == StatusError {
				t.Fatal(st.Detail)
			}
			if ok && cue.Text == "Hello" {
				return
			}
		case <-timeout:
			t.Fatal(session.Cues())
		}
	}
}
