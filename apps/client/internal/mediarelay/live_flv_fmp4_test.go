package mediarelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"
)

func TestFLVLiveAACPlaceholder(t *testing.T) {
	empty := flvTestTag(8, 0, 0xaf, 0)
	config := flvTestTag(8, 0, 0xaf, 0, 0x12, 0x10)
	packet := flvTestTag(8, 20, 0xaf, 1, 1, 2)
	count := 0
	emit := func(init, data []byte, start, d time.Duration, key, disc bool) error {
		count++
		if !bytes.Contains(init, []byte("mp4a")) || bytes.Count(data, []byte("traf")) != 2 || disc {
			t.Fatal("missing AAC track or unexpected discontinuity")
		}
		return nil
	}
	in := flvTestInput(empty, config, flvTestFrame(0, true), empty, packet)
	if err := segmentFLVLive(t.Context(), bytes.NewReader(in), emit); err != nil || count != 1 {
		t.Fatal(err, count)
	}
	for _, tag := range [][]byte{flvTestTag(8, 0, 0xaf, 0, 0x12), packet} {
		in = flvTestInput(empty, flvTestFrame(0, true), tag)
		if err := segmentFLVLive(t.Context(), bytes.NewReader(in), emit); err == nil {
			t.Fatal("accepted truncated config or raw AAC without config")
		}
	}
}

func TestFLVLiveBoundaries(t *testing.T) {
	in := flvTestInput(flvTestFrame(700, false), flvTestFrame(900, true), flvTestFrame(1000, false), flvTestFrame(1300, false), flvTestFrame(1380, true), flvTestFrame(50, false), flvTestFrame(90, true))
	type part struct {
		start, duration int64
		key, disc       bool
	}
	want := []part{{900, 400, true, false}, {1300, 80, false, false}, {1380, 80, true, false}, {90, 40, true, true}}
	var first []byte
	err := segmentFLVLive(t.Context(), bytes.NewReader(in), func(init, data []byte, start, d time.Duration, key, disc bool) error {
		if first == nil {
			first = bytes.Clone(init)
		}
		if !bytes.Equal(first, init) || !bytes.Contains(init, []byte("avcC")) {
			t.Fatal("init")
		}
		n := binary.BigEndian.Uint32(data)
		if string(data[4:8]) != "moof" || string(data[n+4:n+8]) != "mdat" || int(n+binary.BigEndian.Uint32(data[n:])) != len(data) {
			t.Fatal("fragment framing")
		}
		off := bytes.Index(data, []byte("tfdt"))
		if binary.BigEndian.Uint64(data[off+8:]) != uint64(start.Milliseconds()*90) {
			t.Fatal("decode clock")
		}
		if got := (part{start.Milliseconds(), d.Milliseconds(), key, disc}); len(want) == 0 || got != want[0] {
			t.Fatalf("got %+v remaining %+v", got, want)
		}
		want = want[1:]
		return nil
	})
	if err != nil || len(want) != 0 {
		t.Fatal(err, want)
	}
}

func TestFLVLiveFallbackAndCancel(t *testing.T) {
	in := flvTestInput(flvTestFrame(123, true), flvTestTag(8, 133, 0x2f, 255, 251, 144, 0), flvTestFrame(163, false))
	err := segmentFLVLive(t.Context(), bytes.NewReader(in), func(init, data []byte, start, d time.Duration, key, disc bool) error {
		if init != nil || data[0] != 0x47 || start != 123*time.Millisecond || !key || disc {
			t.Fatal("TS fallback")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err = segmentFLVLive(ctx, bytes.NewReader(flvTestInput(flvTestFrame(0, true), flvTestFrame(400, false))), func([]byte, []byte, time.Duration, time.Duration, bool, bool) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestFLVLiveFFmpeg(t *testing.T) {
	ff := os.Getenv("GOTUBE_FLV_FFMPEG")
	if ff == "" {
		t.Skip("set GOTUBE_FLV_FFMPEG to test live remux with FFmpeg")
	}
	for _, codec := range []string{"libopenh264", "libkvazaar"} {
		for _, audio := range []string{"aac", "libmp3lame", "none"} {
			t.Run(codec+"-"+audio, func(t *testing.T) {
				args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25"}
				if audio != "none" {
					args = append(args, "-f", "lavfi", "-i", "sine=sample_rate=44100", "-c:a", audio)
				}
				args = append(args, "-t", "1.2", "-c:v", codec, "-g", "15", "-f", "flv", "pipe:1")
				cmd := exec.CommandContext(t.Context(), ff, args...)
				var log bytes.Buffer
				cmd.Stderr = &log
				src, err := cmd.Output()
				if err != nil {
					t.Fatal(err, log.String())
				}
				var out bytes.Buffer
				count := 0
				err = segmentFLVLive(t.Context(), bytes.NewReader(src), func(init, data []byte, start, d time.Duration, key, disc bool) error {
					if init == nil || disc || d <= 0 || d > 450*time.Millisecond {
						t.Fatal("fragment", count, d, disc)
					}
					if count == 0 {
						if !key {
							t.Fatal("missing key")
						}
						idx := bytes.Index(init, []byte("tkhd"))
						if idx < 0 || binary.BigEndian.Uint32(init[idx+80:]) != 160<<16 || binary.BigEndian.Uint32(init[idx+84:]) != 96<<16 {
							t.Fatal("SPS dimensions")
						}
						out.Write(init)
					}
					count++
					out.Write(data)
					return nil
				})
				if err != nil || count < 3 {
					t.Fatal(err, count)
				}
				args = []string{"-v", "error", "-xerror", "-i", "pipe:0", "-map", "0:v"}
				if audio != "none" {
					args = append(args, "-map", "0:a")
				}
				cmd = exec.CommandContext(t.Context(), ff, append(args, "-f", "null", "-")...)
				cmd.Stdin = &out
				if msg, err := cmd.CombinedOutput(); err != nil {
					t.Fatal(err, string(msg))
				}
			})
		}
	}
}

func TestFLVLiveLateTrackAndWrap(t *testing.T) {
	const base = 1<<32 - 200
	first := flvTestFrame(base, true)
	first[13], first[14], first[15] = 255, 255, 246 // -10ms CTS
	in := flvTestInput(first, flvTestFrame(200, false), flvTestTag(8, 230, 175, 0, 0x12, 0x10), flvTestTag(8, 230, 175, 1, 1, 2), flvTestFrame(240, false), flvTestFrame(600, false))
	in[4] |= 4
	count := 0
	err := segmentFLVLive(t.Context(), bytes.NewReader(in), func(init, data []byte, start, d time.Duration, key, disc bool) error {
		if !bytes.Contains(init, []byte("mp4a")) || disc || key != (count == 0) || start.Milliseconds() != base+400*int64(count) {
			t.Fatal(count, start, key, disc)
		}
		if count < 2 && d != 400*time.Millisecond {
			t.Fatal(d)
		}
		if count == 0 {
			off := bytes.Index(data, []byte("trun"))
			if off < 0 || data[off+4] != 1 || int32(binary.BigEndian.Uint32(data[off+28:])) != -900 {
				t.Fatal("negative CTS")
			}
		}
		count++
		return nil
	})
	if err != nil || count != 3 {
		t.Fatal(err, count)
	}
}
