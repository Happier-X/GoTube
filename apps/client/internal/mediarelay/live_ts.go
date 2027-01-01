package mediarelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

const (
	tsSize     = 188
	tsHz       = 90000
	tsWrap     = 1 << 33
	tsMaxBytes = 32 << 20
	tsMaxWait  = 15 * time.Second
)

var tsInvalid = errors.New("live TS: invalid transport stream")
var tsNoKey = errors.New("live TS: no usable keyframe within limit")

type tsSegmenter struct {
	live                           *tsLiveOutput
	decodeStart                    int64
	recovery                       bool
	ctx                            context.Context
	emit                           func([]byte, time.Duration, bool) error
	pat, pmt                       tsTable
	mapPID, video                  uint16
	hevc                           bool
	params                         [3][]byte // VPS (HEVC only), SPS, PPS
	cc                             [8192]byte
	segment, group, pes            []byte
	deadline                       time.Time
	scanned                        int
	start, last, clock, step       int64
	haveTime, discontinuity, reset bool
}

// segmentTS consumes aligned packets. The caller owns r and interrupts any
// blocked read on cancellation. Hold one video PES with its interleaved
// packets so an Annex B start code can straddle transport packets.
func segmentTS(ctx context.Context, r io.Reader, emit func(data []byte, duration time.Duration, discontinuity bool) error) error {
	return readTS(ctx, r, emit, nil)
}

func readTS(ctx context.Context, r io.Reader, emit func([]byte, time.Duration, bool) error, live *tsLiveOutput) error {
	if r == nil || (emit == nil && live == nil) {
		return tsInvalid
	}
	s := tsSegmenter{live: live, ctx: ctx, emit: emit, step: 3600, deadline: time.Now().Add(tsMaxWait)}
	br := bufio.NewReaderSize(r, 32<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		p, err := br.Peek(tsSize)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if err != io.EOF {
				return err
			}
			if len(p) != 0 {
				return io.ErrUnexpectedEOF
			}
			if err := s.tsFrame(); err != nil {
				return err
			}
			if len(s.segment) == 0 {
				return tsNoKey
			}
			return s.tsFlush(s.last-s.start+s.step, s.clock-s.decodeStart+s.step)
		}
		if s.scanned > tsMaxBytes-tsSize || time.Now().After(s.deadline) {
			return tsNoKey
		}
		s.scanned += tsSize
		if err := s.tsPacket(p); err != nil {
			return err
		}
		br.Discard(tsSize)
	}
}

func tsPID(p []byte) uint16 { return binary.BigEndian.Uint16(p[1:]) & 0x1fff }
func tsOffset(p []byte) int {
	if p[3]&0x20 != 0 {
		return 5 + int(p[4])
	}
	return 4
}

func (s *tsSegmenter) tsPacket(p []byte) error {
	off := tsOffset(p)
	payload := p[3]&0x10 != 0
	if p[0] != 0x47 || p[1]&0x80 != 0 || p[3]&0xc0 != 0 || off > tsSize || payload != (off < tsSize) {
		return tsInvalid
	}
	pid := tsPID(p)
	first := p[1]&0x40 != 0
	switch {
	case pid == 0:
		return s.tsTablePacket(&s.pat, p[off:], first)
	case pid == s.mapPID:
		return s.tsTablePacket(&s.pmt, p[off:], first)
	case pid == 0x1fff || s.video == 0:
		return nil
	case pid == s.video:
		if first && payload {
			if err := s.tsFrame(); err != nil {
				return err
			}
			if len(s.pes) > 0 {
				s.group = s.group[:0]
			}
			s.pes = s.pes[:0]
		} else if len(s.pes) == 0 {
			return nil
		}
		if off > 5 && p[5]&0x80 != 0 {
			s.reset = true
		}
		s.pes = append(s.pes, p[off:]...)
	}
	s.group = append(s.group, p...)
	return nil
}

// Retain complete sections, including descriptors and CRC, even for PMTs
// spanning several packets. Repacketize with pointer_field zero at each cut.
type tsTable struct{ partial, section []byte }

func tsLength(b []byte) int { return int(binary.BigEndian.Uint16(b) & 0xfff) }

func (s *tsSegmenter) tsTablePacket(t *tsTable, b []byte, first bool) error {
	if len(b) == 0 {
		return nil
	}
	if first {
		off := 1 + int(b[0])
		if off >= len(b) {
			return tsInvalid
		}
		b = b[off:]
		t.partial = t.partial[:0]
	} else if len(t.partial) == 0 {
		return nil
	}
	t.partial = append(t.partial, b...)
	if len(t.partial) < 3 {
		return nil
	}
	n := 3 + tsLength(t.partial[1:])
	if n < 12 || n > 1024 {
		return tsInvalid
	}
	if len(t.partial) < n {
		return nil
	}
	section := t.partial[:n]
	t.partial = t.partial[:0]
	if section[5]&1 == 0 || bytes.Equal(section, t.section) {
		return nil
	}
	end := n - 4
	if t == &s.pat {
		if section[0] != 0 {
			return tsInvalid
		}
		for i := 8; i+4 <= end; i += 4 {
			if binary.BigEndian.Uint16(section[i:]) == 0 {
				continue
			}
			pid := binary.BigEndian.Uint16(section[i+2:]) & 0x1fff
			if pid == 0 || pid == 0x1fff || (s.mapPID != 0 && pid != s.mapPID) {
				return tsInvalid
			}
			s.mapPID = pid
			t.section = bytes.Clone(section)
			return nil
		}
	} else {
		if section[0] != 2 || end < 12 {
			return tsInvalid
		}
		for i := 12 + tsLength(section[10:]); i+5 <= end; {
			kind, pid := section[i], tsPID(section[i:])
			i += 5 + tsLength(section[i+3:])
			if i > end {
				return tsInvalid
			}
			if kind != 0x1b && kind != 0x24 {
				continue
			}
			if pid == 0 || pid == 0x1fff || pid == s.mapPID || (s.video != 0 && (pid != s.video || s.hevc != (kind == 0x24))) {
				return tsInvalid
			}
			s.video, s.hevc = pid, kind == 0x24
			t.section = bytes.Clone(section)
			return nil
		}
	}
	return tsInvalid
}

func (s *tsSegmenter) tsWriteTable(pid uint16, section []byte) {
	p := [tsSize]byte{0x47, 0x40 | byte(pid>>8), byte(pid), 0x10, 0}
	off := 5
	for len(section) > 0 {
		n := copy(p[off:], section)
		section = section[n:]
		for j := off + n; j < tsSize; j++ {
			p[j] = 0xff
		}
		s.segment = append(s.segment, p[:]...)
		off = 4
		p[1] &^= 0x40
	}
}

func (s *tsSegmenter) tsFlush(ticks, decodeTicks int64) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if len(s.segment) > tsMaxBytes {
		return tsNoKey
	}
	data := s.segment
	s.segment = nil // ownership passes to emit
	for p := data; len(p) > 0; p = p[tsSize:] {
		pid := tsPID(p)
		if p[3]&0x10 != 0 {
			s.cc[pid] = (s.cc[pid] + 1) & 15
		}
		p[3] = p[3]&0xf0 | s.cc[pid]
	}
	disc := s.discontinuity
	s.discontinuity = false
	var err error
	if s.live != nil {
		err = s.live.flush(s, data, ticks, decodeTicks, disc)
	} else {
		err = s.emit(data, tsDuration(ticks), disc)
	}
	if err != nil {
		return err
	}
	return s.ctx.Err()
}

func tsTimestamp(b []byte) int64 {
	return int64(b[0]&14)<<29 | int64(b[1])<<22 | int64(b[2]>>1)<<15 | int64(b[3])<<7 | int64(b[4]>>1)
}

func (s *tsSegmenter) tsFrame() error {
	b := s.pes
	if len(b) == 0 {
		return nil
	}
	if len(b) < 14 || !bytes.HasPrefix(b, []byte{0, 0, 1}) || b[7]&0x80 == 0 || b[8] < 5 {
		return tsInvalid
	}
	if n := int(binary.BigEndian.Uint16(b[4:])); n != 0 && n+6 > len(b) {
		return io.ErrUnexpectedEOF
	}
	off := 9 + int(b[8])
	if off >= len(b) {
		return tsInvalid
	}
	pts := tsTimestamp(b[9:])
	stamp := pts
	if b[7]&0x40 != 0 {
		if b[8] < 10 {
			return tsInvalid
		}
		stamp = tsTimestamp(b[14:]) // DTS avoids B-frame presentation reordering
	}
	if s.haveTime {
		delta := (stamp-s.clock+tsWrap/2)&(tsWrap-1) - tsWrap/2
		stamp = s.clock + delta
		if delta < -tsHz || delta > 15*tsHz {
			s.reset = true
		}
		if s.reset {
			stamp &= tsWrap - 1
		} else if delta > 0 && delta <= tsHz {
			s.step = delta
		}
	}
	if s.reset && len(s.segment) > 0 {
		if err := s.tsFlush(s.last-s.start+s.step, s.clock-s.decodeStart+s.step); err != nil {
			return err
		}
		s.discontinuity = true
	}
	// Measure cuts on the presentation timeline. Open GOPs can have
	// different decode delays at consecutive random access points.
	s.clock = stamp
	stamp += ((pts - stamp + tsWrap/2) & (tsWrap - 1)) - tsWrap/2
	if !s.haveTime || s.reset {
		s.start, s.last = stamp, stamp
	}
	s.reset = false
	s.haveTime = true
	s.last = max(s.last, stamp)
	elapsed := stamp - s.start
	if elapsed > 15*tsHz {
		return tsNoKey
	}
	s.recovery = false
	key, insert, extra := s.tsAccessUnit(b[off:])
	cut := int64(2*tsHz - tsHz/10)
	if s.live != nil && (s.hevc || s.recovery || s.live.remux) {
		cut = tsHz / 2
	}
	if key && (len(s.segment) == 0 || elapsed >= cut) {
		if len(s.segment) > 0 {
			s.tsFinishInterleaved()
			if err := s.tsFlush(elapsed, s.clock-s.decodeStart); err != nil {
				return err
			}
		}
		s.start, s.last = stamp, stamp
		s.decodeStart = s.clock
		if s.live != nil {
			s.live.remux = s.live.remux || s.hevc || s.recovery
			s.live.audio, s.live.compatible = tsLiveAudio(s.pmt.section)
		}
		s.deadline = time.Now().Add(tsMaxWait)
		s.scanned = len(s.group)
		s.tsWriteTable(0, s.pat.section)
		s.tsWriteTable(s.mapPID, s.pmt.section)
		if len(extra) > 0 {
			s.tsInsert(off+insert, extra)
			return nil
		}
	}
	if len(s.segment) > 0 {
		s.segment = append(s.segment, s.group...)
	}
	return nil
}

// An audio PES may straddle a video keyframe. Keep its continuation
// packets in this group with the preceding segment until the next PUSI.
func (s *tsSegmenter) tsFinishInterleaved() {
	var started [8192]bool
	keep := s.group[:0]
	for p := s.group; len(p) > 0; p = p[tsSize:] {
		pid := tsPID(p)
		if p[1]&0x40 != 0 {
			started[pid] = true
		}
		if pid != s.video && !started[pid] && p[3]&0x10 != 0 {
			s.segment = append(s.segment, p[:tsSize]...)
		} else {
			keep = append(keep, p[:tsSize]...)
		}
	}
	s.group = keep
}

// Inspect the first VCL NAL. Cache parameter sets for encoders that only
// send them at startup. Keep an access unit delimiter before any insertion.
func (s *tsSegmenter) tsAccessUnit(b []byte) (bool, int, []byte) {
	var recovery bool
	var seen [3]bool
	marker := []byte{0, 0, 1}
	insert := 0
	for pos := bytes.Index(b, marker); pos >= 0 && pos+3 < len(b); {
		start := pos + 3
		next := bytes.Index(b[start:], marker)
		end := len(b)
		pos = -1
		if next >= 0 {
			pos = start + next
			end = pos
		}
		nal := bytes.TrimRight(b[start:end], "\x00")
		if len(nal) == 0 {
			continue
		}
		typ := int(nal[0] & 31)
		param := -1
		var key, vcl, aud bool
		if s.hevc {
			typ = int(nal[0] >> 1 & 63)
			key, vcl, aud = typ >= 16 && typ <= 21, typ <= 31, typ == 35
			if typ >= 32 && typ <= 34 {
				param = typ - 32
			}
		} else {
			key, vcl, aud = typ == 5, typ >= 1 && typ <= 5, typ == 9
			if typ == 6 && len(nal) <= 65536 {
				recovery = recovery || tsImmediateRecovery(nal[1:])
			}
			if recovery && (typ == 1 || typ == 2) {
				key = true
				s.recovery = true
			}
			if typ == 7 || typ == 8 {
				param = typ - 6
			}
		}
		if aud {
			insert = end
		}
		if param >= 0 && len(nal) <= 65536 {
			seen[param] = true
			s.params[param] = append(s.params[param][:0], nal...)
		}
		if !vcl {
			continue
		}
		if !key {
			return false, 0, nil
		}
		var extra []byte
		for i, p := range s.params {
			if i == 0 && !s.hevc {
				continue
			}
			if len(p) == 0 {
				return false, 0, nil
			}
			if !seen[i] {
				extra = append(extra, 0, 0, 0, 1)
				extra = append(extra, p...)
			}
		}
		return true, insert, extra
	}
	return false, 0, nil
}

// Expand just the packet at the insertion point. Its adaptation field
// (including PCR) stays intact. Video PES permits an unspecified length.
func (s *tsSegmenter) tsInsert(at int, extra []byte) {
	offset := 0
	for p := s.group; len(p) > 0; p = p[tsSize:] {
		if tsPID(p) != s.video {
			s.segment = append(s.segment, p[:tsSize]...)
			continue
		}
		off := tsOffset(p)
		payload := p[off:tsSize]
		for i := 4; i <= 5; i++ {
			if i >= offset && i-offset < len(payload) {
				payload[i-offset] = 0
			}
		}
		if at >= offset+len(payload) {
			offset += len(payload)
			s.segment = append(s.segment, p[:tsSize]...)
			continue
		}
		data := append(bytes.Clone(payload[:at-offset]), extra...)
		data = append(data, payload[at-offset:]...)
		copy(payload, data)
		s.segment = append(s.segment, p[:tsSize]...)
		data = data[len(payload):]
		for len(data) > 0 {
			q := [tsSize]byte{0x47, p[1] & 0x1f, p[2], 0x10}
			n := min(184, len(data))
			if n < 184 {
				q[3] = 0x30
				q[4] = byte(183 - n)
				for j := 6; j < tsSize-n; j++ {
					q[j] = 0xff
				}
			}
			copy(q[tsSize-n:], data[:n])
			s.segment = append(s.segment, q[:]...)
			data = data[n:]
		}
		s.segment = append(s.segment, p[tsSize:]...)
		return
	}
}
