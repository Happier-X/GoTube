package mediarelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
	"testing/iotest"
	"time"
)

func tsTestPacket(pid uint16, first bool, b []byte) []byte {
	p := bytes.Repeat([]byte{0xff}, 188)
	p[0], p[1], p[2], p[3] = 0x47, byte(pid>>8), byte(pid), 0x30
	if first {
		p[1] |= 0x40
	}
	p[4], p[5] = byte(183-len(b)), 0
	copy(p[188-len(b):], b)
	return p
}

func tsTestTables(codec byte) []byte {
	pat := []byte{0, 0, 0xb0, 13, 0, 1, 0xc1, 0, 0, 0, 1, 0xe1, 0, 0, 0, 0, 0}
	pmt := []byte{0, 2, 0xb0, 23, 0, 1, 0xc1, 0, 0, 0xe1, 1, 0xf0, 0, codec, 0xe1, 1, 0xf0, 0, 15, 0xe1, 2, 0xf0, 0, 0, 0, 0, 0}
	data := tsTestPacket(256, true, pmt[:12])
	return bytes.Join([][]byte{tsTestPacket(0, true, pat), data, tsTestPacket(256, false, pmt[12:])}, nil)
}

func tsTestFrame(ticks int64, nals ...byte) []byte {
	pes := []byte{0, 0, 1, 0xe0, 0, 0, 0x80, 0x80, 5,
		0x21 | byte(ticks>>29)&14, byte(ticks >> 22), byte(ticks>>14)&0xfe | 1, byte(ticks >> 7), byte(ticks<<1) | 1}
	for _, typ := range nals {
		pes = append(pes, 0, 0, 1, typ, 1, 2)
	}
	binary.BigEndian.PutUint16(pes[4:], uint16(len(pes)-6))
	n := len(pes) - 4
	return append(tsTestPacket(257, true, pes[:n]), tsTestPacket(257, false, pes[n:])...)
}

func TestTSSegment(t *testing.T) {
	for _, codec := range []byte{0x1b, 0x24} {
		params, key, inter := []byte{7, 8}, byte(5), byte(1)
		if codec == 0x24 {
			params, key, inter = []byte{64, 66, 68}, 42, 2
		}
		stream := tsTestTables(codec)
		base := int64(tsWrap - tsHz)
		stream = append(stream, tsTestFrame(base-3600, inter)...)
		var sound []byte
		for i := 0; i < 125; i++ {
			nals := []byte{inter}
			if i%25 == 0 {
				nals = []byte{key}
			}
			if i == 0 {
				nals = append(params, key)
			}
			stream = append(stream, tsTestFrame(base+int64(i)*3600, nals...)...)
			stream = append(stream, tsTestPacket(258, true, []byte{byte(i)})...)
		}
		var segments, snapshots [][]byte
		var durations []time.Duration
		err := segmentTS(t.Context(), iotest.OneByteReader(bytes.NewReader(stream)), func(data []byte, d time.Duration, disc bool) error {
			if disc {
				t.Fatal("unexpected discontinuity")
			}
			segments = append(segments, data)
			snapshots = append(snapshots, bytes.Clone(data))
			durations = append(durations, d)
			return nil
		})
		if err != nil || len(segments) != 3 {
			t.Fatalf("codec %x: %v %v", codec, durations, err)
		}
		cc := map[uint16]byte{}
		for i, data := range segments {
			if !bytes.Equal(data, snapshots[i]) || durations[i] != []time.Duration{2 * time.Second, 2 * time.Second, time.Second}[i] {
				t.Fatalf("segment %d: %v", i, durations)
			}
			if tsPID(data) != 0 || tsPID(data[188:]) != 256 {
				t.Fatal("missing tables")
			}
			var first []byte
			done := false
			for len(data) > 0 {
				p := data[:188]
				data = data[188:]
				pid := tsPID(p)
				if prev, ok := cc[pid]; ok && p[3]&15 != (prev+1)&15 {
					t.Fatalf("cc pid %d", pid)
				}
				cc[pid] = p[3] & 15
				switch pid {
				case 258:
					sound = append(sound, p[tsOffset(p):]...)
				case 257:
					if p[1]&64 != 0 && len(first) > 0 {
						done = true
					}
					if !done {
						first = append(first, p[tsOffset(p):]...)
					}
				}
			}
			for _, typ := range append(params, key) {
				if !bytes.Contains(first, []byte{0, 0, 1, typ, 1, 2}) {
					t.Fatalf("missing NAL %x in %x", typ, first)
				}
			}
		}
		if len(sound) != 125 {
			t.Fatal(len(sound))
		}
		for i, v := range sound {
			if int(v) != i {
				t.Fatal("audio reordered")
			}
		}
	}
}

func TestTSReset(t *testing.T) {
	stream := tsTestTables(27)
	for _, v := range []int64{8 * tsHz, 0} {
		stream = append(stream, tsTestFrame(v, 7, 8, 5)...)
	}
	count := 0
	err := segmentTS(t.Context(), bytes.NewReader(stream), func(_ []byte, d time.Duration, disc bool) error {
		if disc != (count == 1) || d != 40*time.Millisecond {
			t.Fatalf("%v %v", d, disc)
		}
		count++
		return nil
	})
	if err != nil || count != 2 {
		t.Fatal(count, err)
	}
}

func TestTSErrors(t *testing.T) {
	sentinel := errors.New("stop")
	emit := func([]byte, time.Duration, bool) error { return sentinel }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	valid := append(tsTestTables(27), tsTestFrame(0, 7, 8, 5)...)
	if err := segmentTS(ctx, bytes.NewReader(valid), emit); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	noKey := append(tsTestTables(27), tsTestFrame(0, 7, 8, 1)...)
	noKey = append(noKey, tsTestFrame(16*tsHz, 1)...)
	for _, tc := range []struct {
		r    io.Reader
		want error
	}{
		{bytes.NewReader(valid), sentinel},
		{bytes.NewReader(valid[:len(valid)-1]), io.ErrUnexpectedEOF},
		{bytes.NewReader(make([]byte, 188)), tsInvalid},
		{bytes.NewReader(noKey), tsNoKey},
		{iotest.ErrReader(sentinel), sentinel},
	} {
		if err := segmentTS(t.Context(), tc.r, emit); !errors.Is(err, tc.want) {
			t.Fatalf("got %v want %v", err, tc.want)
		}
	}
}

func TestTSPresentationTime(t *testing.T) {
	stream := tsTestTables(0x24)
	for i, pts := range []int64{54000, 226800, 399600} {
		frame := tsTestFrame(pts, 64, 66, 68, 38)
		p := frame[tsOffset(frame):188]
		// The first decode interval is only 1.32s despite a 1.92s display interval.
		dts := tsTestFrame([]int64{0, 118800, 291600}[i], 2)
		header := bytes.Clone(p[:14])
		header[7], header[8], header[9] = 0xc0, 10, header[9]|0x10
		header[5] += 5
		header = append(header, dts[tsOffset(dts)+9:tsOffset(dts)+14]...)
		header[14] &^= 0x30
		header[14] |= 0x10
		stream = append(stream, tsTestPacket(257, true, append(header, p[14:]...))...)
		stream = append(stream, frame[188:]...)
	}
	count := 0
	err := segmentTS(t.Context(), bytes.NewReader(stream), func(_ []byte, d time.Duration, _ bool) error {
		if count < 2 && d != 1920*time.Millisecond {
			t.Fatal(d)
		}
		count++
		return nil
	})
	if err != nil || count != 3 {
		t.Fatal(count, err)
	}
}

func TestTSKeyWait(t *testing.T) {
	stream := tsTestTables(27)
	for i := 0; i <= 17; i++ {
		stream = append(stream, tsTestFrame(int64(i)*tsHz, 1)...)
	}
	err := segmentTS(t.Context(), io.MultiReader(bytes.NewReader(stream), iotest.ErrReader(io.ErrClosedPipe)), func([]byte, time.Duration, bool) error {
		t.Fatal("emitted without keyframe")
		return nil
	})
	if !errors.Is(err, tsNoKey) {
		t.Fatal(err)
	}
}

func TestTSAudioAcrossCut(t *testing.T) {
	stream := tsTestTables(27)
	stream = append(stream, tsTestFrame(0, 7, 8, 5)...)
	stream = append(stream, tsTestPacket(258, true, []byte{1})...)
	stream = append(stream, tsTestFrame(2*tsHz, 5)...)
	stream = append(stream, tsTestPacket(258, false, []byte{2})...)
	stream = append(stream, tsTestPacket(258, true, []byte{3})...)
	var sound [][]byte
	err := segmentTS(t.Context(), bytes.NewReader(stream), func(data []byte, _ time.Duration, _ bool) error {
		var track []byte
		for p := data; len(p) > 0; p = p[188:] {
			if tsPID(p) == 258 {
				track = append(track, p[tsOffset(p):188]...)
			}
		}
		sound = append(sound, track)
		return nil
	})
	if err != nil || len(sound) != 2 || !bytes.Equal(sound[0], []byte{1, 2}) || !bytes.Equal(sound[1], []byte{3}) {
		t.Fatal(sound, err)
	}
}
