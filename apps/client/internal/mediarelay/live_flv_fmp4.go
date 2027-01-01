// Adapted from MyDouyin b832a7eb (Apache-2.0), flv_fmp4.go. See ../mytv/NOTICE.
package mediarelay

import (
	"bytes"
	"context"

	"errors"
	"io"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
)

type flvLive struct {
	expectAudio          bool
	pending              int
	emit                 func(init, data []byte, start, duration time.Duration, key, disc bool) error
	init                 []byte
	video                []media.FLVLiveSample
	audio                [][]byte
	config               media.FLVLiveAudio
	audioBase, audioNext int64
	audioDurations       []uint32 // allocated only for a gap inside a fragment
	size                 int
	seq                  uint32
}

// segmentFLVLive shares segmentFLV's reader ownership and cancellation rules.
// init is immutable and may be shared. Each fragment owns its data.
func segmentFLVLive(ctx context.Context, r io.Reader, emit func(init, data []byte, start, duration time.Duration, key, disc bool) error) error {
	s := &flvStream{ctx: ctx, live: &flvLive{emit: emit}}
	s.emit = func(data []byte, d time.Duration, disc bool) error {
		return emit(nil, data, time.Duration(s.start)*time.Millisecond, d, true, disc)
	}
	return s.readFLV(r)
}

func (s *flvStream) liveAudioConfig(a media.FLVLiveAudio) error {
	l := s.live
	if l.config == a {
		return nil
	}
	if l.config.Rate != 0 || l.init != nil {
		if err := s.flvBreak(); err != nil {
			return err
		}
	}
	l.config = a
	return s.flushPendingFLV()
}

func (s *flvStream) liveAAC(b []byte) error {
	return s.liveAudioConfig(media.FLVLiveAAC(b))
}

func (s *flvStream) liveMP3(b []byte) error {
	var config media.FLVLiveAudio
	for len(b) > 0 {
		a, n := media.FLVLiveMP3(b)
		if n == 0 || config.Rate != 0 && a != config {
			return s.fallbackFLVTS()
		}
		config = a
		b = b[n:]
	}
	return s.liveAudioConfig(config)
}

// An incomplete or unsupported MPEG audio frame cannot be indexed by
// trun. Preserve the opening GOP when switching back to the TS writer.
func (s *flvStream) fallbackFLVTS() error {
	l := s.live
	if s.active && (!l.video[0].Key || s.audio == flvTSStreamAAC) {
		if err := s.flvBreak(); err != nil {
			return err
		}
	}
	s.live = nil
	s.disc = s.emitted
	if !s.active {
		return nil
	}
	s.mux.buf = make([]byte, 2*flvTSPacketSize)
	for _, v := range l.video {
		if err := s.ctx.Err(); err != nil {
			return err
		}
		f, err := s.flvNAL(flvFrame{video: true, cts: v.CTS}, v.Data)
		if err != nil {
			return err
		}
		if err = s.writeFLVTS(f, v.DTS); err != nil {
			return err
		}
	}
	for i, b := range l.audio {
		dts := (l.audioBase + int64(i)*int64(l.config.Samples)) * 1000 / int64(l.config.Rate)
		if err := s.writeFLVTS(flvFrame{data: b}, dts); err != nil {
			return err
		}
	}
	return nil
}

func (s *flvStream) addLive(f flvFrame, dts int64) error {
	l := s.live
	l.size += len(f.data)
	if l.size > flvMaxSegment {
		return errors.New("flv: segment too large")
	}
	data := bytes.Clone(f.data)
	if f.video {
		l.video = append(l.video, media.FLVLiveSample{DTS: dts, CTS: f.cts, Key: f.key, Data: data})
		return nil
	}
	// Compare FLV media time with the sample clock, independent of
	// delivery speed and player rate. A tag may contain several MP3 frames.
	pos := (dts*int64(l.config.Rate) + 500) / 1000
	step := int64(l.config.Samples)
	overlap := l.audioNext-pos > 2*step
	for len(data) > 0 {
		n := len(data)
		if s.audio == flvTSStreamMP3 {
			_, n = media.FLVLiveMP3(data)
		}
		if n == 0 || len(l.audio) >= flvMaxTags {
			return errors.New("flv: invalid audio frame count")
		}
		frame := data[:n:n]
		data = data[n:]
		gap := pos - l.audioNext
		if overlap && gap < -step/2 {
			pos += step // overlapping prefix, keep any new MP3 frames
			continue
		}
		if l.audioNext == 0 || gap > 2*step {
			if count := len(l.audio); count > 0 {
				// Hold the preceding sample until the next real frame.
				if l.audioDurations == nil {
					l.audioDurations = make([]uint32, count)
					for i := range l.audioDurations {
						l.audioDurations[i] = l.config.Samples
					}
				}
				l.audioDurations[count-1] += uint32(gap)
			}
			l.audioNext = pos
		}
		if len(l.audio) == 0 {
			l.audioBase = l.audioNext
		}
		l.audio = append(l.audio, frame)
		if l.audioDurations != nil {
			l.audioDurations = append(l.audioDurations, l.config.Samples)
		}
		l.audioNext += step
		pos += step
	}
	return nil
}

func (s *flvStream) flushPendingFLV() error {
	l := s.live
	if l.pending == 0 {
		return nil
	}
	rest := l.video[l.pending:]
	l.video, l.pending = l.video[:l.pending], 0
	if err := s.emitLive(rest[0].DTS); err != nil {
		return err
	}
	s.start = rest[0].DTS
	l.video = rest
	for _, v := range rest {
		l.size += len(v.Data)
	}
	return nil
}

func (s *flvStream) flushLive(end int64) error {
	if err := s.flushPendingFLV(); err != nil {
		return err
	}
	return s.emitLive(end)
}

func (s *flvStream) emitLive(end int64) error {
	l := s.live
	if l.init == nil {
		var err error
		l.init, err = media.FLVLiveInit(s.video.kind == flvTSStreamHEVC, s.video.config, s.video.sps, l.config)
		if err != nil {
			return err
		}
	}
	l.seq++
	data := media.FLVLiveFragment(l.seq, l.video, end, l.audio, uint64(l.audioBase), l.audioDurations)
	if len(data) > flvMaxSegment {
		return errors.New("flv: fragment too large")
	}
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if err := l.emit(l.init, data, time.Duration(s.start)*time.Millisecond, time.Duration(end-s.start)*time.Millisecond, l.video[0].Key, s.disc); err != nil {
		return err
	}
	l.video, l.audio, l.size = nil, nil, 0
	l.audioDurations = nil
	s.emitted, s.disc = true, false
	return s.ctx.Err()
}
