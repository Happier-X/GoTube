package main

import (
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"testing"
)

func TestDesktopAudioFallback(t *testing.T) {
	tracks := []media.AudioTrack{
		{TrackNum: 1, Codec: "E-AC-3", Language: "zh"},
		{TrackNum: 2, Codec: "AC-3", Language: "zh"},
		{TrackNum: 3, Codec: "AAC", Language: "en", Default: true},
		{TrackNum: 4, Codec: "AAC", Language: "zh"},
	}
	var f desktopAudioFallback
	for _, code := range []string{"hls-error", "hevc-unsupported", "media-error"} {
		if f.next(tracks, 1, code) != 0 {
			t.Fatal(code)
		}
	}
	if f.next(tracks, 1, "decode-error") != 4 || f.next(tracks, 4, "decode-error") != 0 {
		t.Fatal("expected same-language AAC then stop")
	}
	f = desktopAudioFallback{}
	if f.next(tracks[:2], 1, "dolby-unsupported") != 2 || f.next(tracks[:2], 2, "decode-error") != 0 {
		t.Fatal("Dolby fallback loop")
	}
}
func TestDesktopCodecDiagnosis(t *testing.T) {
	if desktopFailure("unsupported-source", false, true) != dolbyMissing || desktopFailure("decode-error", true, false) != hevcFailure {
		t.Fatal("lost MKV metadata")
	}
	for _, code := range []string{"hevc-unsupported", "dolby-unsupported", "hls-error", "dash-error", "unsupported-source"} {
		reason := desktopFailure(code, false, false)
		tt := newTestUI(t, func() { desktopCodecHelp(reason) }, 600, 180)
		_, ok := tt.Find("查看 Microsoft Store 的 HEVC 视频扩展")
		if ok != (code == "hevc-unsupported") {
			t.Fatal(code, tt.Texts())
		}
	}
}
