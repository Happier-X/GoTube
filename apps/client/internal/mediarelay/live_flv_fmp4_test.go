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
	"testing/synctest"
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
		for _, audio := range []string{"aac", "libmp3lame", "none", "aac-gap"} {
			t.Run(codec+"-"+audio, func(t *testing.T) {
				gap := audio == "aac-gap"
				if gap {
					audio = "aac"
				}
				args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25"}
				if audio != "none" {
					args = append(args, "-f", "lavfi", "-i", "sine=sample_rate=44100", "-c:a", audio)
				}
				if gap {
					// Repeat the loss so reordered video cannot put every gap at a cut.
					args = append(args, "-af", "aselect='not(between(mod(t,0.30),0.10,0.20))'")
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
				explicit := false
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
					moof := data[:binary.BigEndian.Uint32(data)]
					if i := bytes.LastIndex(moof, []byte("trun")); i >= 0 && binary.BigEndian.Uint32(moof[i+4:]) == 0x301 {
						explicit = true
					}
					count++
					out.Write(data)
					return nil
				})
				if err != nil || count < 3 {
					t.Fatal(err, count)
				}
				if gap && !explicit {
					t.Fatal("missing audio duration correction")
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

func TestFLVLiveAudioClock(t *testing.T) {
	packet := func(ms uint32, id byte) []byte { return flvTestTag(8, ms, 175, 1, id) }
	config := flvTestTag(8, 0, 175, 0, 0x12, 0x10)
	type run struct {
		base      uint64
		ids       []byte
		durations []uint32
		disc      bool
	}
	check := func(t *testing.T, tags [][]byte, want []run) {
		t.Helper()
		in := flvTestInput(append([][]byte{config}, tags...)...)
		be := binary.BigEndian
		err := segmentFLVLive(t.Context(), bytes.NewReader(in), func(_, data []byte, start, d time.Duration, key, disc bool) error {
			moof := data[:be.Uint32(data)]
			video := bytes.Index(moof, []byte("trun"))
			if off := be.Uint32(moof[video+12:]); int(off) != len(moof)+8 || data[off+5] != 0xab {
				t.Fatal("bad video offset", off)
			}
			if bytes.Count(moof, []byte("traf")) == 1 {
				return nil
			}
			if len(want) == 0 {
				t.Fatal("unexpected audio", start)
			}
			w := want[0]
			want = want[1:]
			base := be.Uint64(moof[bytes.LastIndex(moof, []byte("tfdt"))+8:])
			trun := moof[bytes.LastIndex(moof, []byte("trun")):]
			count, off := be.Uint32(trun[8:]), be.Uint32(trun[12:])
			if base != w.base || disc != w.disc || int(count) != len(w.ids) || !bytes.Equal(data[off:], w.ids) {
				t.Fatalf("at %v: base %d disc %t count %d audio %v, want %+v", start, base, disc, count, data[off:], w)
			}
			entries := trun[16:]
			for i := range w.ids {
				dur, expected := uint32(1024), uint32(1024)
				if trun[6]&1 != 0 {
					dur, entries = be.Uint32(entries), entries[4:]
				}
				if w.durations != nil {
					expected = w.durations[i]
				}
				if dur != expected || be.Uint32(entries) != 1 {
					t.Fatalf("sample %d duration %d want %d", i, dur, expected)
				}
				entries = entries[4:]
			}
			return nil
		})
		if err != nil || len(want) != 0 {
			t.Fatal(err, want)
		}
	}
	t.Run("jitter and missing frames", func(t *testing.T) {
		check(t, [][]byte{flvTestFrame(0, true), packet(0, 1), packet(25, 2), packet(45, 3), packet(170, 4), packet(192, 5), flvTestFrame(215, true), packet(218, 6)},
			[]run{{0, []byte{1, 2, 3, 4, 5}, []uint32{1024, 1024, 7497 - 2048, 1024, 1024}, false}, {7497 + 2048, []byte{6}, nil, false}})
	})
	t.Run("overlap across cut", func(t *testing.T) {
		check(t, [][]byte{flvTestFrame(0, true), packet(350, 1), packet(373, 2), packet(396, 3), packet(419, 4), packet(442, 5), flvTestFrame(400, false), packet(400, 6), packet(465, 7)},
			[]run{{15435, []byte{1, 2, 3, 4, 5}, nil, false}, {15435 + 5120, []byte{7}, nil, false}})
	})
	t.Run("missing fragment and restart", func(t *testing.T) {
		check(t, [][]byte{flvTestFrame(0, true), packet(0, 1), flvTestFrame(400, false), flvTestFrame(800, false), packet(806, 2), flvTestFrame(0, true), packet(1, 3)},
			[]run{{0, []byte{1}, nil, false}, {35545, []byte{2}, nil, false}, {44, []byte{3}, nil, true}})
	})
	t.Run("persistent drift", func(t *testing.T) {
		// 24 ms at 44.1 kHz adds 34.4 samples of error per frame.
		// Frame 60 crosses the two-frame tolerance at sample 63504.
		var tags [][]byte
		var want []run
		for i := uint32(0); i < 400; i++ {
			ms := i * 24
			tags = append(tags, flvTestFrame(ms, true), packet(ms, byte(i)))
			base := uint64(i/60)*63504 + uint64(i%60)*1024
			want = append(want, run{base, []byte{byte(i)}, nil, false})
		}
		check(t, tags, want)
	})
}

func TestFLVLiveMP3Overlap(t *testing.T) {
	// MPEG-1 Layer III, 128 kb/s at 48 kHz, 24 ms per frame.
	tag := func(ms uint32, ids ...byte) []byte {
		body := []byte{0x2f}
		for _, id := range ids {
			frame := make([]byte, 384)
			copy(frame, []byte{255, 251, 148, 0, id})
			body = append(body, frame...)
		}
		return flvTestTag(8, ms, body...)
	}
	in := flvTestInput(flvTestFrame(0, true), tag(0, 1, 2, 3, 4), tag(24, 2, 3, 4, 5), tag(120, 6))
	count := 0
	err := segmentFLVLive(t.Context(), bytes.NewReader(in), func(_, data []byte, _, _ time.Duration, _, _ bool) error {
		count++
		be := binary.BigEndian
		moof := data[:be.Uint32(data)]
		run := moof[bytes.LastIndex(moof, []byte("trun")):]
		payload := data[be.Uint32(run[12:]):]
		if be.Uint32(run[8:]) != 6 || len(payload) != 6*384 {
			t.Fatal("MP3 frame count", len(payload))
		}
		for i := range 6 {
			if payload[384*i+4] != byte(i+1) {
				t.Fatal("MP3 frame order", i)
			}
		}
		return nil
	})
	if err != nil || count != 1 {
		t.Fatal(err, count)
	}
}

func TestFLVLiveDeliveryRate(t *testing.T) {
	// Feed the same media in 400 ms chunks at 1x, 2x and 0.5x virtual
	// wall-clock speed. Both tfdt clocks and all trun entries must match.
	var reference []byte
	for _, interval := range []time.Duration{400 * time.Millisecond, 200 * time.Millisecond, 800 * time.Millisecond} {
		synctest.Test(t, func(t *testing.T) {
			r, w := io.Pipe()
			defer r.Close()
			go func() {
				defer w.Close()
				_, _ = w.Write(flvTestInput(flvTestTag(8, 0, 175, 0, 0x12, 0x10)))
				for ms := uint32(0); ms < 1600; ms += 400 {
					time.Sleep(interval)
					_, _ = w.Write(flvTestFrame(ms, ms == 0))
					for i := uint32(0); i < 17; i++ {
						_, _ = w.Write(flvTestTag(8, ms+i*23, 175, 1, byte(i)))
					}
				}
			}()
			var out []byte
			err := segmentFLVLive(t.Context(), r, func(_, data []byte, _, d time.Duration, _, _ bool) error {
				if d != 400*time.Millisecond {
					t.Fatal("media duration", d)
				}
				out = append(out, data...)
				return nil
			})
			if err != nil || len(out) == 0 {
				t.Fatal("remux", err)
			}
			if reference == nil {
				reference = out
			} else if !bytes.Equal(reference, out) {
				t.Fatal("delivery interval changed media", interval)
			}
		})
	}
}
