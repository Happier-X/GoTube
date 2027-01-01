package media

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestWindowsDolbyProbe(t *testing.T) {
	if !decoderUnknown.playable() || !decoderAvailable.playable() || decoderMissing.playable() {
		t.Fatal("only confirmed absence should disable a decoder")
	}
	for _, codec := range []string{"A_AC3", "A_EAC3"} {
		t.Logf("%s eligible on this host: %t", codec, systemDecodes(codec))
	}
	if !systemDecodes("A_AAC") {
		t.Fatal("Dolby probe affected AAC")
	}
}

func TestWindowsDolbySelection(t *testing.T) {
	old := systemDecodes
	defer func() { systemDecodes = old }()
	video := testMKVTrack(1, 1, "V_MPEG4/ISO/AVC", []byte{1, 66, 0, 31, 255, 225, 0}, testMKVVideo())
	ac3 := testMKVTrack(2, 2, "A_AC3", nil)
	eac3 := testMKVTrack(5, 2, "A_EAC3", nil)
	aac := testMKVTrack(6, 2, "A_AAC", []byte{0x11, 0x90})
	second := testMKVTrack(7, 2, "A_AAC", []byte{0x11, 0x90})
	for _, tc := range []struct {
		name         string
		tracks       [][]byte
		available    string
		want, active uint64
		count        int
		failure      string
	}{
		{"fallback", [][]byte{ac3, eac3, aac}, "", 0, 6, 1, ""},
		{"manual AAC", [][]byte{ac3, aac, second}, "", 7, 7, 2, ""},
		{"manual missing", [][]byte{aac, eac3}, "", 5, 0, 0, "A_EAC3"},
		{"Dolby only", [][]byte{ac3, eac3}, "", 0, 0, 0, "A_AC3"},
		{"manual supported", [][]byte{ac3, aac, eac3}, "A_EAC3", 5, 5, 2, ""},
		{"AC3 available", [][]byte{eac3, ac3, aac}, "A_AC3", 0, 2, 2, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			systemDecodes = func(codec string) bool { return codec == tc.available }
			raw := buildPGSMKVWithTracks(t, append([][]byte{video}, tc.tracks...)...)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.ServeContent(w, r, "movie.mkv", time.Time{}, bytes.NewReader(raw))
			}))
			defer server.Close()
			s, err := Open(t.Context(), server.Client(), server.URL, tc.want)
			if tc.failure != "" {
				if !errors.Is(err, ErrDolbyUnavailable) || !errors.Is(err, ErrNeedsExternalPlayer) || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("expected missing %s, got %v", tc.failure, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if s.HEVC || s.Active != tc.active || len(s.Audio) != tc.count {
				t.Fatalf("HEVC=%t active=%d tracks=%+v", s.HEVC, s.Active, s.Audio)
			}
		})
	}
}
