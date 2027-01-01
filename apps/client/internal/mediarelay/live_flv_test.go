package mediarelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"time"
)

func flvTestTag(kind byte, ts uint32, b ...byte) []byte {
	n := len(b)
	h := []byte{kind, byte(n >> 16), byte(n >> 8), byte(n), byte(ts >> 16), byte(ts >> 8), byte(ts), byte(ts >> 24), 0, 0, 0}
	return binary.BigEndian.AppendUint32(append(h, b...), uint32(n+11))
}

func flvTestInput(tags ...[]byte) []byte {
	h := []byte{'F', 'L', 'V', 1, 1, 0, 0, 0, 9, 0, 0, 0, 0}
	h = append(h, flvTestTag(9, 0, 0x17, 0, 0, 0, 0, 1, 66, 0, 30, 255, 225, 0, 2, 103, 66, 1, 0, 2, 104, 1)...)
	for _, tag := range tags {
		h = append(h, tag...)
	}
	return h
}

func flvTestFrame(ts uint32, key bool) []byte {
	flag, nal := byte(0x27), byte(0x41)
	if key {
		flag, nal = 0x17, 0x65
	}
	return flvTestTag(9, ts, flag, 1, 0, 0, 0, 0, 0, 0, 2, nal, 0xab)
}

func TestFLVSegments(t *testing.T) {
	for _, audio := range []byte{0, 15, 3} {
		tags := [][]byte{flvTestFrame(0, false), flvTestFrame(100, true)}
		switch audio {
		case 15:
			tags = append(tags, flvTestTag(8, 100, 175, 0, 0x12, 0x10), flvTestTag(8, 110, 175, 1, 1, 2, 3))
		case 3:
			tags = append(tags, flvTestTag(8, 110, 47, 255, 251, 144, 100))
		}
		tags = append(tags, flvTestFrame(1100, true), flvTestFrame(2090, false), flvTestFrame(2100, true), flvTestFrame(2140, false))
		var first, snapshot []byte
		var durations []time.Duration
		counters := map[uint16]byte{}
		err := segmentFLV(t.Context(), bytes.NewReader(flvTestInput(tags...)), func(b []byte, d time.Duration, disc bool) error {
			if disc || len(b)%188 != 0 || len(b) < 564 {
				t.Fatal("bad TS segment")
			}
			for p := b; len(p) > 0; p = p[188:] {
				pid := binary.BigEndian.Uint16(p[1:]) & 8191
				if p[0] != 71 || p[3]&15 != counters[pid] {
					t.Fatal("sync or continuity", pid)
				}
				counters[pid] = (counters[pid] + 1) & 15
			}
			for _, off := range []int{5, 193} {
				n := int(b[off+2]) + 3
				if flvMpegTSCRC32(b[off:off+n]) != 0 {
					t.Fatal("PSI CRC")
				}
			}
			if b[5] != 0 || b[193] != 2 || b[205] != 27 || b[381]&0x50 != 0x50 || !bytes.Contains(b, []byte{0, 0, 0, 1, 103, 66, 0, 0, 0, 1, 104, 1, 0, 0, 0, 1, 101, 171}) {
				t.Fatal("missing tables, PCR or keyframe headers")
			}
			if first == nil {
				first, snapshot = b, bytes.Clone(b)
				if audio == 0 && b[195] != 18 || audio != 0 && b[210] != audio {
					t.Fatal("wrong PMT")
				}
				if audio == 15 && !bytes.Contains(b, []byte{255, 241, 80, 128, 1, 95, 252, 1, 2, 3}) {
					t.Fatal("ADTS")
				}
			}
			durations = append(durations, d)
			return nil
		})
		if err != nil || len(durations) != 2 || durations[0] != 2*time.Second || durations[1] != 80*time.Millisecond || !bytes.Equal(first, snapshot) {
			t.Fatal(audio, err, durations)
		}
	}
}

func TestFLVClock(t *testing.T) {
	var flags []bool
	in := flvTestInput(flvTestFrame(^uint32(999), true), flvTestFrame(1000, true), flvTestFrame(0, true))
	err := segmentFLV(t.Context(), bytes.NewReader(in), func(b []byte, d time.Duration, disc bool) error {
		if len(flags) == 0 && d != 2*time.Second {
			t.Fatal(d)
		}
		if len(flags) == 1 {
			var want [6]byte
			flvEncodePCR(want[:], (1<<32+1000)*90+63000)
			if !bytes.Equal(b[382:388], want[:]) {
				t.Fatal("PCR wrap")
			}
		}
		flags = append(flags, disc)
		return nil
	})
	if err != nil || len(flags) != 3 || flags[0] || flags[1] || !flags[2] {
		t.Fatal(err, flags)
	}
}

func TestFLVErrors(t *testing.T) {
	valid := flvTestInput(flvTestFrame(0, true))
	stop := errors.New("stop")
	emit := func([]byte, time.Duration, bool) error { return stop }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := segmentFLV(ctx, bytes.NewReader(valid), emit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := segmentFLV(t.Context(), bytes.NewReader(valid), emit); err != stop {
		t.Fatal(err)
	}
	if err := segmentFLV(t.Context(), bytes.NewReader(valid[:len(valid)-1]), emit); err != io.ErrUnexpectedEOF {
		t.Fatal(err)
	}
	for i, b := range [][]byte{
		[]byte("not an FLV stream"),
		flvTestInput(flvTestFrame(0, false)),
		flvTestInput(flvTestFrame(0, true), flvTestFrame(flvMaxWaitMS+1, false)),
		flvTestInput(bytes.Repeat(flvTestTag(18, 0), flvMaxTags+1)),
		flvTestInput([]byte{9, 129, 0, 0, 0, 0, 0, 0, 0, 0, 0}),
		flvTestInput(flvTestTag(9, 0, 23, 1, 0, 0, 0, 255, 255, 255, 255)),
		flvTestInput(flvTestTag(8, 0, 175, 1, 0)),
	} {
		if err := segmentFLV(t.Context(), bytes.NewReader(b), emit); err == nil || err == stop {
			t.Fatal(i, err)
		}
	}
}

func TestFLVEnhancedHEVC(t *testing.T) {
	cfg := make([]byte, 23)
	cfg[0], cfg[21], cfg[22] = 1, 3, 3
	for typ := byte(32); typ <= 34; typ++ {
		cfg = append(cfg, typ, 0, 1, 0, 2, typ<<1, 1)
	}
	header := flvTestInput()[:13]
	sequence := append([]byte{0x90, 'h', 'v', 'c', '1'}, cfg...)
	in := append(header, flvTestTag(9, 0, sequence...)...)
	in = append(in, flvTestTag(9, 0, 0x93, 'h', 'v', 'c', '1', 0, 0, 0, 2, 38, 1)...)
	err := segmentFLV(t.Context(), bytes.NewReader(in), func(b []byte, d time.Duration, disc bool) error {
		if b[205] != 36 || !bytes.Contains(b, []byte{0, 0, 0, 1, 64, 1, 0, 0, 0, 1, 66, 1, 0, 0, 0, 1, 68, 1, 0, 0, 0, 1, 38, 1}) {
			t.Fatal("HEVC headers")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
