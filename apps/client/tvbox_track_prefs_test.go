package main

import (
	"strings"
	"testing"
	"time"
)

func TestVODTrackChoices(t *testing.T) {
	film := watchFilm()
	var cache vodWatchCache
	dir := t.TempDir()
	m := &vodManager{watch: cache.open(dir)}
	r := vodRecorder{store: m.watch, entry: (vodCursor{film, 0, 0}).checkpoint("原画")}
	r.rememberAudio("English commentary https://example.com/private")
	if !r.record(videoState{Ready: true, PositionMS: 12400, DurationMS: 95000}, time.Now()) {
		t.Fatal("checkpoint")
	}
	r.rememberSubtitle("off")
	if err := m.watch.FlushHistory(); err != nil {
		t.Fatal(err)
	}
	var fresh vodWatchCache
	m.watch = fresh.open(dir)
	ref := film.bookmark()
	h, ok := m.history(ref)
	if !ok || h.SubtitleChoice != "off" || strings.Contains(h.AudioChoice, "private") || h.Position != 12400*time.Millisecond {
		t.Fatal(h)
	}
	identity := func(s string) string { return s }
	if preferredTrack(h.AudioChoice, []string{"国语", "eng"}, identity) != 1 {
		t.Fatal("language fallback")
	}
	if preferredTrack(trackKey("en-US"), []string{"eng", "en-US"}, identity) != 1 {
		t.Fatal("exact label must win")
	}
	if preferredTrack(trackKey("日语"), []string{"eng", "und"}, identity) != -1 {
		t.Fatal("unrelated track")
	}
	ref.VodID += "2"
	if _, ok = m.history(ref); ok {
		t.Fatal("choices leaked to other title")
	}
}
