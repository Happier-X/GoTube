package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestDesktopPreloadBudget(t *testing.T) {
	duration := 2 * time.Hour
	end := duration - 90*time.Second
	pos := end - 30*time.Second
	for _, tc := range []struct {
		speed float64
		ahead time.Duration
		want  bool
	}{
		{1, 8 * time.Second, true}, {1, 7999 * time.Millisecond, false}, {2, 15 * time.Second, false}, {2, 16 * time.Second, true}, {0.5, 30 * time.Second, false},
	} {
		if got := preloadBudgetUntil(false, pos, duration, 98, tc.speed, end, pos+tc.ahead); got != tc.want {
			t.Fatalf("budget %+v: %v", tc, got)
		}
	}
}

func TestDesktopStagePromotion(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	player := &platformPlayer{cancel: cancel}
	player.stagePlayback()
	st := platformVideoState{Ready: true, Duration: time.Minute}
	if player.stageReady(st) {
		t.Fatal("metadata alone is not enough")
	}
	player.bufferState.end = 3 * time.Second
	if !player.stageReady(st) {
		t.Fatal("expected buffered head")
	}
	st.Position = 5 * time.Second
	if player.stageReady(st) {
		t.Fatal("wrong starting position")
	}
	player.command("volume", .35)
	var received bool
	player.OnState(func(platformVideoState) { received = true })
	if player.staging || ctx.Err() != nil || len(player.pending) != 1 {
		t.Fatal("lost polling session or volume")
	}
	player.receive(st)
	if !received {
		t.Fatal("lost foreground listener")
	}
	player.Destroy()
	if ctx.Err() == nil {
		t.Fatal("polling not canceled")
	}
}

func TestDesktopVODRelayHandoff(t *testing.T) {
	for _, tc := range []struct {
		name, ext                  string
		headers, disableAds, relay bool
	}{
		{"filtered HLS", "m3u8", false, false, true},
		{"unfiltered HLS", "m3u8", false, true, true},
		{"headerless DASH", "mpd", false, true, true},
		{"header HLS", "m3u8", true, true, true},
		{"file", "mp4", false, false, true},
		{"indexed FLV", "flv", false, false, true},
		{"DASH", "mpd", true, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			profile := offlineFixture(t, func(*http.Request) string { t.Fatal("unexpected remote resolution"); return "" })
			cursor := vodCursor{watchFilm(), 0, 1}
			cursor.film.detail.Routes[0].Episodes[1].URL = "https://cdn.example/next." + tc.ext
			stage := profile.stageVOD(t.Context(), cursor, "")
			if stage == nil {
				t.Fatal("stage rejected")
			}
			if tc.headers {
				stage.video.headers = map[string]string{"User-Agent": "TestPlayer"}
			}
			p := &preparedEpisode{vod: stage, client: profile.api, index: 1, media: stage.video.media, player: &platformPlayer{}, state: platformVideoState{Ready: true, Duration: time.Minute}, expires: time.Now().Add(time.Minute)}
			defer p.release()
			src, err := p.stageSource(settings{DisablePlaybackAdBlock: tc.disableAds})
			if err != nil || tc.relay != (src != p.media) || tc.relay != (p.closeRelay != nil) {
				t.Fatalf("unexpected transport %q %v", src, err)
			}
			if !tc.relay {
				return
			}
			if !strings.HasPrefix(src, "http://127.0.0.1:") {
				t.Fatal(src)
			}
			ctx, cancel := context.WithCancel(t.Context())
			b := episodeBuffer{target: 1, cancel: cancel, staged: ui.NewSignal(p)}
			a := app{api: profile.api, preloadWifi: ui.NewSignal(true)}
			if b.takeVOD(&a, cursor) != p || ctx.Err() == nil {
				t.Fatal("ownership not transferred")
			}
			probe := func() bool {
				req, _ := http.NewRequestWithContext(t.Context(), "OPTIONS", src, nil)
				r, err := (&http.Client{Timeout: time.Second}).Do(req)
				if err != nil {
					return false
				}
				r.Body.Close()
				return r.StatusCode == http.StatusNoContent
			}
			if !probe() {
				t.Fatal("handoff stopped relay")
			}
			p.release()
			deadline := time.Now().Add(time.Second)
			for probe() {
				if time.Now().After(deadline) {
					t.Fatal("relay still running")
				}
				time.Sleep(10 * time.Millisecond)
			}
		})
	}
}
