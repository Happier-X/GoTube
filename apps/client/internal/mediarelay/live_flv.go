package mediarelay

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"time"
)

const (
	flvTargetMS   = 2000
	flvMaxWaitMS  = 15000
	flvMaxTag     = 8 << 20
	flvMaxSegment = 24 << 20
	flvMaxTags    = 8192
)

type flvStream struct {
	ctx                         context.Context
	emit                        func([]byte, time.Duration, bool) error
	video                       flvVideo
	audio, segmentAudio         byte
	adts                        [2]byte
	mux                         flvTSMuxer
	disc, emitted               bool
	start, lastVideo, end, step int64
}

// segmentFLV consumes a complete stream. The caller owns r and must interrupt
// any blocking Read on cancellation. Only EOF between tags is a clean end.
func segmentFLV(ctx context.Context, r io.Reader, emit func(data []byte, duration time.Duration, discontinuity bool) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s := flvStream{ctx: ctx, emit: emit}
	s.mux.pcrLag = 63000
	var h [11]byte
	read := func(b []byte) error {
		_, err := io.ReadFull(r, b)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == io.EOF {
			return io.ErrUnexpectedEOF
		}
		return err
	}
	if err := read(h[:9]); err != nil {
		return err
	}
	offset := binary.BigEndian.Uint32(h[5:9])
	if string(h[:4]) != "FLV\x01" || offset < 9 || offset > 65536 {
		return errors.New("flv: invalid header")
	}
	extra := make([]byte, offset-9+4)
	if err := read(extra); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(extra[len(extra)-4:]) != 0 {
		return errors.New("flv: invalid first tag offset")
	}
	var tags, total int
	var origin uint32
	var haveOrigin bool
	var body []byte
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		_, err := io.ReadFull(r, h[:])
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err == io.EOF {
			if len(s.mux.buf) == 0 {
				return errors.New("flv: ended without a usable keyframe")
			}
			return s.flvFlush(s.end)
		}
		if err != nil {
			return err
		}
		size := int(h[1])<<16 | int(h[2])<<8 | int(h[3])
		if size > flvMaxTag || (h[0] != 8 && h[0] != 9 && h[0] != 18) {
			return errors.New("flv: invalid tag type or size")
		}
		tags++
		total += size + 15
		if tags > flvMaxTags || total > flvMaxSegment+flvMaxTag {
			return errors.New("flv: keyframe input limit exceeded")
		}
		if cap(body) < size+4 {
			body = make([]byte, size+4)
		}
		body = body[:size+4]
		if err := read(body); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(body[size:]) != uint32(size+11) {
			return errors.New("flv: invalid previous tag size")
		}
		var f flvFrame
		switch h[0] {
		case 9:
			f, err = s.flvVideoTag(body[:size])
		case 8:
			f, err = s.flvAudioTag(body[:size])
		}
		if err != nil {
			return err
		}
		if f.data == nil {
			continue
		}
		raw := binary.BigEndian.Uint32(h[4:8])>>8 | uint32(h[7])<<24
		if !haveOrigin {
			origin, haveOrigin = raw, true
		}
		// Signed differences let adjacent timestamps straddle the 32-bit wrap.
		elapsed := int64(int32(raw - origin))
		if elapsed > flvMaxWaitMS {
			return errors.New("flv: keyframe timeout")
		}
		if f.video && len(s.mux.buf) > 0 && s.start+elapsed < s.lastVideo {
			if err := s.flvBreak(); err != nil {
				return err
			}
			origin, elapsed = raw, 0
		}
		// Allow one frame of jitter around a two-second GOP.
		if f.key && (len(s.mux.buf) == 0 || elapsed >= flvTargetMS-50) {
			next := int64(raw)
			if len(s.mux.buf) > 0 {
				next = s.start + elapsed
				if err := s.flvFlush(next); err != nil {
					return err
				}
			}
			origin, elapsed, tags, total = raw, 0, 0, 0
			s.start = next
			s.lastVideo = s.start
			s.step = 40
			s.end = s.start + s.step
			// Reserve PSI until the first audio packet identifies the track.
			s.mux.buf = make([]byte, 2*flvTSPacketSize)
		}
		if len(s.mux.buf) == 0 || elapsed < 0 {
			continue
		}
		// Include the largest PES header, PCR adaptation and packet padding.
		packets := (len(f.data) + 19 + 8 + 183) / 184
		if len(s.mux.buf)+packets*flvTSPacketSize > flvMaxSegment {
			return errors.New("flv: segment too large")
		}
		dts := s.start + elapsed
		ticks := flvTSBasePTS90k + dts*90
		if f.video {
			if delta := dts - s.lastVideo; delta > 0 && delta <= 1000 {
				s.step = delta
			}
			s.lastVideo = dts
			s.end = max(s.end, dts+s.step)
			s.mux.flvWriteVideoPES(ticks+f.cts*90, ticks, f.key, f.data)
		} else {
			if s.segmentAudio != 0 && s.segmentAudio != s.audio {
				return errors.New("flv: audio codec changed within segment")
			}
			s.segmentAudio = s.audio
			s.end = max(s.end, dts+1)
			s.mux.flvWriteAudioPES(ticks, f.data, false)
		}

	}
}

func (s *flvStream) flvBreak() error {
	if len(s.mux.buf) > 0 {
		if err := s.flvFlush(s.end); err != nil {
			return err
		}
	}
	s.disc = s.emitted
	return nil
}

func (s *flvStream) flvFlush(end int64) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	out := s.mux.buf
	s.mux.buf = out[: 0 : 2*flvTSPacketSize]
	s.mux.flvWritePAT()
	s.mux.flvWritePMT(s.video.kind, s.segmentAudio)
	s.mux.buf = nil
	if err := s.emit(out, time.Duration(end-s.start)*time.Millisecond, s.disc); err != nil {
		return err
	}
	s.segmentAudio = 0
	s.emitted = true
	s.disc = false
	return s.ctx.Err()
}
