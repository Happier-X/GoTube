// Adapted from MyDouyin b832a7eb (Apache-2.0). GoTube live TS routing.
// See ../mytv/NOTICE.
package mediarelay

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
)

type tsLiveOutput struct {
	emit              func([]byte, []byte, time.Duration, time.Duration, bool, bool) error
	remux, compatible bool
	audio             uint16
	initAudio         uint16 // audio PID associated with the last emitted init
	seq               uint32
	init              []byte
}

func segmentTSLive(ctx context.Context, r io.Reader, emit func(init, data []byte, start, duration time.Duration, key, disc bool) error) error {
	if emit == nil {
		return tsInvalid
	}
	return readTS(ctx, r, nil, &tsLiveOutput{emit: emit})
}

func tsDuration(t int64) time.Duration {
	return time.Duration(t/tsHz)*time.Second + time.Duration(t%tsHz)*time.Second/tsHz
}

// Preserve TS when an audio track would be lost, including private AC-3
// streams. A second AAC track cannot be represented by this two-track mux.
func tsLiveAudio(p []byte) (uint16, bool) {
	var audio uint16
	end := len(p) - 4
	for i := 12 + tsLength(p[10:]); i < end; {
		if i+5 > end {
			return 0, false
		}
		switch p[i] {
		case 0x0f:
			if audio != 0 {
				return 0, false
			}
			audio = tsPID(p[i:])
			if audio == 0 || audio == 0x1fff {
				return 0, false
			}
		case 0x24, 0x1b, 0x15:
		default:
			return 0, false
		}
		i += 5 + tsLength(p[i+3:])
		if i > end {
			return 0, false
		}
	}
	return audio, true
}

func (o *tsLiveOutput) flush(s *tsSegmenter, data []byte, ticks, decodeTicks int64, disc bool) error {
	var init []byte
	if o.remux && o.compatible {
		mux := media.TSLiveMux{HEVC: s.hevc, Start: s.decodeStart, HasAudio: o.audio != 0}
		if tsLivePES(s.ctx, data, s.video, mux.Video) && (o.audio == 0 || tsLivePES(s.ctx, data, o.audio, mux.Audio)) {
			if header, frag := mux.Fragment(o.seq+1, decodeTicks); len(frag) > 0 && len(frag) <= tsMaxBytes {
				init, data, ticks = header, frag, decodeTicks
			}
		}
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	// The reader pins the video PID and codec. With the same audio track,
	// a partial PES must not switch an established fMP4 window back to TS.
	if init == nil && o.init != nil && o.compatible && o.audio == o.initAudio {
		return io.ErrUnexpectedEOF
	}
	if bytes.Equal(init, o.init) {
		init = o.init
	} else if o.seq != 0 {
		disc = true
	}
	o.init = init
	o.initAudio = o.audio
	o.seq++
	return o.emit(init, data, tsDuration(s.decodeStart&(tsWrap-1)), tsDuration(ticks), true, disc)
}

// Read complete PES from the already aligned, bounded segment. The TS
// remains intact until both tracks have been successfully converted.
func tsLivePES(ctx context.Context, data []byte, pid uint16, feed func([]byte, int64, int64) bool) bool {
	var b []byte
	finish := func() bool {
		if len(b) < 14 || !bytes.HasPrefix(b, []byte{0, 0, 1}) || b[7]&0x80 == 0 || b[8] < 5 {
			return false
		}
		end := len(b)
		if n := int(binary.BigEndian.Uint16(b[4:])); n > 0 {
			end = n + 6
		}
		off := 9 + int(b[8])
		if off >= end || end > len(b) {
			return false
		}
		pts := tsTimestamp(b[9:])
		dts := pts
		if b[7]&0x40 != 0 {
			if b[8] < 10 {
				return false
			}
			dts = tsTimestamp(b[14:])
		}
		return feed(b[off:end], pts, dts)
	}
	for p := data; len(p) > 0; p = p[tsSize:] {
		if ctx.Err() != nil {
			return false
		}
		if tsPID(p) != pid || p[3]&0x10 == 0 {
			continue
		}
		if p[1]&0x40 != 0 {
			if len(b) > 0 && !finish() {
				return false
			}
			b = b[:0]
		} else if len(b) == 0 {
			return false
		}
		b = append(b, p[tsOffset(p):tsSize]...)
	}
	return len(b) > 0 && finish()
}

func tsImmediateRecovery(b []byte) bool {
	return media.TSLiveRecovery(b)
}
