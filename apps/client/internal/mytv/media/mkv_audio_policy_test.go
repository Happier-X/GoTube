package media

import (
	"bytes"
	"errors"
	"testing"
)

func TestMKVAndroidAudioFallback(t *testing.T) {
	video := testMKVTrack(1, 1, "V_MPEGH/ISO/HEVC", testHVCC(), testMKVVideo())
	aac := testMKVTrack(2, 2, "A_AAC", []byte{0x11, 0x90})
	for _, codec := range []string{"A_DTS", "A_TRUEHD", "A_FLAC", "A_OPUS", "A_UNKNOWN"} {
		t.Run(codec, func(t *testing.T) {
			other := testMKVTrack(3, 2, codec, nil)
			for _, payload := range [][][]byte{{video, other}, {video, other, aac}, {video, aac, other}} {
				tracks := parseMKVTracks(bytes.Join(payload, nil))
				for _, want := range []uint64{0, 2, 3} {
					if _, err := planMKVTracksWithPolicy(tracks, want, true); !errors.Is(err, ErrNeedsExternalPlayer) {
						t.Fatalf("Android tracks=%d want=%d: %v", len(tracks), want, err)
					}
				}
				sel, err := planMKVTracks(tracks, 0)
				if len(payload) == 2 {
					if !errors.Is(err, ErrNeedsExternalPlayer) {
						t.Fatalf("unsupported-only: %v", err)
					}
				} else if err != nil || sel.audio == nil || sel.audio.number != 2 {
					t.Fatalf("Windows lost AAC fallback: %v, %v", sel.audio, err)
				}
			}
		})
	}
}

func TestMKVAndroidAudioSelection(t *testing.T) {
	tracks := parseMKVTracks(bytes.Join([][]byte{
		testMKVTrack(1, 1, "V_MPEGH/ISO/HEVC", testHVCC(), testMKVVideo()),
		testMKVTrack(2, 2, "A_AAC", nil),
		testMKVTrack(3, 2, "A_EAC3", nil),
		testMKVTrack(4, 2, "A_DTS", nil, encodeTestEBML(ebmlIDFlagEnabled, []byte{0})),
		testMKVTrack(5, 17, "S_UNKNOWN", nil),
	}, nil))
	sel, err := planMKVTracksWithPolicy(tracks, 3, true)
	if err != nil || len(sel.audioTracks) != 2 || sel.audio == nil || sel.audio.number != 3 {
		t.Fatalf("supported selection: %v, %v", sel.audio, err)
	}
	if sel, err := planMKVTracksWithPolicy(tracks[:1], 0, true); err != nil || sel.audio != nil {
		t.Fatalf("video only: %v, %v", sel.audio, err)
	}
	tracks[1].zlibCompressed = true
	if _, err := planMKVTracksWithPolicy(tracks, 0, true); !errors.Is(err, ErrNeedsExternalPlayer) {
		t.Fatalf("compressed AAC: %v", err)
	}
}
