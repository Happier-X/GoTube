package mediarelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestTSLiveRecovery(t *testing.T) {
	// PMT with only H.264.
	stream := tsTestTables(0x1b)[:tsSize]
	stream = append(stream, tsTestPacket(256, true, []byte{0, 2, 0xb0, 18, 0, 1, 0xc1, 0, 0, 0xe1, 1, 0xf0, 0, 0x1b, 0xe1, 1, 0xf0, 0, 0, 0, 0, 0})...)
	pes := []byte{0, 0, 1, 0xe0, 0, 0, 128, 192, 10, 0x31, 0, 5, 191, 33, 0x11, 0, 5, 191, 33,
		0, 0, 1, 0x67, 0x42, 0xc0, 0x1e, 0xda, 0x02, 0x80, 0xb7, 0xfe, 0x05,
		0, 0, 1, 0x68, 0xce, 0x3c, 0x80,
		0, 0, 1, 6, 5, 1, 0, 6, 1, 0xc4, 128,
		0, 0, 1, 0x41, 0xb8, 0x20}
	pes[11] = 7 // PTS differs from DTS
	stream = append(stream, tsTestPacket(257, true, pes)...)
	count := 0
	err := segmentTSLive(context.Background(), bytes.NewReader(stream), func(init, data []byte, start, d time.Duration, key, disc bool) error {
		count++
		if !key || disc || start != time.Second || !bytes.Contains(init, []byte("avcC")) || !bytes.Contains(data, []byte("moof")) {
			t.Fatalf("unexpected recovery output %v %v %v %d", start, key, disc, len(init))
		}
		return nil
	})
	if err != nil || count != 1 {
		t.Fatalf("count=%d err=%v", count, err)
	}
	pes[len(pes)-8] = 0x44 // delayed recovery
	stream = append(stream[:2*tsSize], tsTestPacket(257, true, pes)...)
	if err := segmentTSLive(context.Background(), bytes.NewReader(stream), func([]byte, []byte, time.Duration, time.Duration, bool, bool) error { return nil }); !errors.Is(err, tsNoKey) {
		t.Fatalf("delayed recovery: %v", err)
	}
}

// Set GOTUBE_TS_FFMPEG to an FFmpeg with libkvazaar and libopenh264.
func TestTSLiveSamples(t *testing.T) {
	ff := os.Getenv("GOTUBE_TS_FFMPEG")
	if ff == "" {
		t.Skip("optional FFmpeg fixture generator")
	}
	for _, tc := range []struct {
		video, audio string
		mp4          bool
	}{
		{"libkvazaar", "aac", true}, {"libkvazaar", "", true}, {"libkvazaar", "mp2", false}, {"libopenh264", "aac", false},
	} {
		t.Run(tc.video+"_"+tc.audio, func(t *testing.T) {
			args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25"}
			if tc.audio != "" {
				args = append(args, "-f", "lavfi", "-i", "sine=sample_rate=48000", "-c:a", tc.audio)
			}
			args = append(args, "-t", "3.2", "-c:v", tc.video, "-g", "25", "-f", "mpegts", "pipe:1")
			cmd := exec.CommandContext(t.Context(), ff, args...)
			var log bytes.Buffer
			cmd.Stderr = &log
			stream, err := cmd.Output()
			if err != nil {
				t.Fatalf("%v %s", err, log.String())
			}
			var prev time.Duration
			var out, header []byte
			count := 0
			err = segmentTSLive(t.Context(), bytes.NewReader(stream), func(init, data []byte, start, d time.Duration, key, disc bool) error {
				if !key || disc || d <= 0 || start <= prev || (init != nil) != tc.mp4 {
					t.Fatalf("part %d start=%v duration=%v key=%v disc=%v init=%d", count, start, d, key, disc, len(init))
				}
				if count == 0 {
					header = bytes.Clone(init)
					out = bytes.Clone(init)
				}
				if !bytes.Equal(init, header) {
					t.Fatal("init changed")
				}
				if tc.mp4 {
					n := int(binary.BigEndian.Uint32(data))
					if string(data[4:8]) != "moof" || string(data[n+4:n+8]) != "mdat" || n+int(binary.BigEndian.Uint32(data[n:])) != len(data) {
						t.Fatal("invalid fragment")
					}
				}
				out = append(out, data...)
				prev = start
				count++
				return nil
			})
			if err != nil || count < 2 {
				t.Fatalf("parts=%d err=%v", count, err)
			}
			args = []string{"-v", "error", "-xerror", "-i", "pipe:0", "-map", "0:v"}
			if tc.audio != "" {
				args = append(args, "-map", "0:a")
			}
			cmd = exec.CommandContext(t.Context(), ff, append(args, "-f", "null", "-")...)
			cmd.Stdin = bytes.NewReader(out)
			if msg, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v %s", err, msg)
			}
		})
	}
}

func TestTSLiveTruncatedPESKeepsMP4(t *testing.T) {
	// A channel can disconnect on a packet boundary, halfway through the
	// last video PES. Publishing this tail as TS would discard the MP4 map.
	output := tsLiveOutput{
		init: []byte("active"), seq: 1, remux: true, compatible: true,
		emit: func([]byte, []byte, time.Duration, time.Duration, bool, bool) error {
			t.Fatal("published truncated PES")
			return nil
		},
	}
	s := &tsSegmenter{ctx: t.Context(), video: 257, hevc: true}
	tail := tsTestPacket(257, true, []byte{0, 0, 1, 0xe0, 0, 40, 128, 128, 5, 0x21, 0, 1, 0, 1})
	if err := output.flush(s, tail, tsHz, tsHz, false); !errors.Is(err, io.ErrUnexpectedEOF) || output.seq != 1 || string(output.init) != "active" {
		t.Fatal(err, output.seq, output.init)
	}
}

func TestTSLiveResetAndCancel(t *testing.T) {
	stream := tsTestTables(27)
	for _, sec := range []int64{8, 0, 2, 4} {
		stream = append(stream, tsTestFrame(sec*tsHz, 7, 8, 5)...)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	count := 0
	err := segmentTSLive(ctx, bytes.NewReader(stream), func(init, data []byte, start, d time.Duration, key, disc bool) error {
		if init != nil || data[0] != 0x47 || !key || disc != (count == 1) || start != []time.Duration{8 * time.Second, 0, 2 * time.Second}[count] {
			t.Fatalf("part %d start=%v disc=%v", count, start, disc)
		}
		count++
		if count == 3 {
			cancel()
		}
		return nil
	})
	if count != 3 || !errors.Is(err, context.Canceled) {
		t.Fatalf("parts=%d err=%v", count, err)
	}
}
