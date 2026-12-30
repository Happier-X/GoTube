package main

import (
	"encoding/binary"
	"errors"
	"io"
)

const (
	tsClockHz = 90000
	tsMask    = 1<<33 - 1
	tsSize    = 188
)

// A downloaded TS file loses the playlist's discontinuity markers. Align
// timestamps across those boundaries, keeping the audio/video delay intact.
type tsTimeline struct {
	buf                   [256 * tsSize]byte
	offset, expected      int64
	haveExpected, spliced bool
	videoPID              int
	lastDTS, frameTicks   int64
	haveDTS               bool
	last, adjust          [8192]byte // per PID, bit 4 indicates a known counter
}

// Prefer decode order for streams with B frames. Without a DTS, PTS
// also gives the decode time.
func tsDecodeTime(b []byte) int64 {
	if b[7]&0x40 != 0 {
		return tsPTS(b[14:])
	}
	return tsPTS(b[9:])
}

func tsPID(p []byte) int { return int(p[1]&31)<<8 | int(p[2]) }

func tsPES(p []byte) []byte {
	if p[1]&0xc0 != 0x40 || p[3]&0xd0 != 0x10 {
		return nil
	}
	i := 4
	if p[3]&0x20 != 0 {
		i += 1 + int(p[4])
	}
	if i+14 > len(p) {
		return nil
	}
	b := p[i:]
	if b[0] != 0 || b[1] != 0 || b[2] != 1 || (b[3] != 0xbd && (b[3] < 0xc0 || b[3] >= 0xf0)) {
		return nil
	}
	if b[6]&0xc0 != 0x80 || b[7]&0x80 == 0 || b[8] < 5 {
		return nil
	}
	if b[9]&b[11]&b[13]&1 == 0 {
		return nil
	}
	if b[7]&0x40 != 0 && (len(b) < 19 || b[8] < 10 || b[14]&b[16]&b[18]&1 == 0) {
		return nil
	}
	return b
}

func tsPTS(x []byte) int64 {
	return int64(x[0]&14)<<29 | int64(x[1])<<22 | int64(x[2]&254)<<14 | int64(x[3])<<7 | int64(x[4])>>1
}

func shiftTSStamp(x []byte, offset int64) {
	v := (tsPTS(x) + offset) & tsMask
	x[0] = x[0]&0xf1 | byte(v>>29)&14
	x[1] = byte(v >> 22)
	x[2] = byte(v>>14)&254 | 1
	x[3] = byte(v >> 7)
	x[4] = byte(v<<1) | 1
}

func (t *tsTimeline) start(buf []byte, part hlsPart) {
	if part.discontinuity {
		clear(t.adjust[:])
		t.spliced = true
	}
	// Use only a video anchor, never the first audio packet of a different track.
	for len(buf) >= tsSize {
		p := buf[:tsSize]
		b := tsPES(p)
		buf = buf[tsSize:]
		if b == nil || b[3]&0xf0 != 0xe0 {
			continue
		}
		anchor := tsPTS(b[9:])
		// EXTINF can be rounded. Never move an already continuous video
		// clock just because the playlist declares a discontinuity.
		gap := (tsDecodeTime(b) - t.lastDTS) & tsMask
		continuous := t.haveDTS && tsPID(p) == t.videoPID && t.frameTicks > 0 && gap > 0 && gap >= t.frameTicks-1 && gap <= t.frameTicks+1
		if part.discontinuity && t.haveExpected && !continuous {
			t.offset = (t.expected - anchor) & tsMask
		}
		t.expected = (anchor + t.offset + part.ticks) & tsMask
		t.haveExpected = part.ticks > 0
		return
	}
	t.haveExpected = false
	t.haveDTS = false
}

func (t *tsTimeline) packet(p []byte) {
	id := tsPID(p)
	if id == 8191 {
		return
	}
	if t.spliced {
		if t.adjust[id] == 0 {
			delta := byte(0)
			if t.last[id] != 0 {
				delta = (t.last[id] + (p[3] >> 4 & 1) - p[3]) & 15
			}
			t.adjust[id] = 16 | delta
		}
		p[3] = p[3]&0xf0 | (p[3]+t.adjust[id])&15
	}
	t.last[id] = 16 | p[3]&15
	b := tsPES(p)
	if b != nil && b[3]&0xf0 == 0xe0 {
		dts := tsDecodeTime(b)
		t.frameTicks = 0
		if t.haveDTS && t.videoPID == id {
			if step := (dts - t.lastDTS) & tsMask; step <= tsClockHz {
				t.frameTicks = step
			}
		}
		t.lastDTS, t.videoPID, t.haveDTS = dts, id, true
	}
	if t.offset == 0 {
		return
	}
	if p[3]&0x20 != 0 && p[4] >= 7 && p[4] <= 183 && p[5]&0x10 != 0 {
		// Only the 90 kHz base changes. Preserve the PCR extension and reserved bits.
		base := int64(binary.BigEndian.Uint32(p[6:10]))<<1 | int64(p[10]>>7)
		v := (base + t.offset) & tsMask
		binary.BigEndian.PutUint32(p[6:10], uint32(v>>1))
		p[10] = p[10]&127 | byte(v<<7)
	}
	if b != nil {
		shiftTSStamp(b[9:], t.offset)
		if b[7]&0x40 != 0 {
			shiftTSStamp(b[14:], t.offset)
		}
	}
}

func (t *tsTimeline) copySegment(dst io.Writer, src io.Reader, part hlsPart) (int64, error) {
	var total int64
	for {
		// ReadFull would conflate a clean partial buffer with a truncated HTTP body.
		n := 0
		for n < len(t.buf) {
			k, err := src.Read(t.buf[n:])
			n += k
			if err == io.EOF {
				break
			}
			if err != nil {
				return total, err
			}
			if k == 0 {
				return total, io.ErrNoProgress
			}
		}
		if n == 0 {
			return total, nil
		}
		if n%tsSize != 0 {
			return total, errors.New("非完整的 MPEG-TS 分片")
		}
		if total == 0 {
			t.start(t.buf[:n], part)
		}
		for i := 0; i < n; i += tsSize {
			p := t.buf[i : i+tsSize]
			if p[0] != 0x47 {
				return total, errors.New("无效的 MPEG-TS 数据包")
			}
			t.packet(p)
		}
		w, err := dst.Write(t.buf[:n])
		total += int64(w)
		if err != nil {
			return total, err
		}
		if w != n {
			return total, io.ErrShortWrite
		}
		if n < len(t.buf) {
			return total, nil
		}
	}
}
