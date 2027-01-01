package mediarelay

// FLV tag layout and Enhanced RTMP handling adapted from
// MyDouyin b832a7eb internal/media/flv.go, ADTS from dash_ts.go (Apache-2.0).
import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
)

type flvVideo struct {
	kind                byte
	width               int
	params, config, sps []byte
}

var flvBadConfig = errors.New("flv: invalid video configuration")

// Read the parameter arrays in AVCDecoderConfigurationRecord or
// HEVCDecoderConfigurationRecord, retaining only decoder parameter sets.
func flvConfig(kind byte, b []byte) (flvVideo, error) {
	v := flvVideo{kind: kind}
	if len(b) < 7 || len(b) > 256<<10 || b[0] != 1 {
		return v, flvBadConfig
	}
	v.config = bytes.Clone(b)
	arrays := 2
	if kind == flvTSStreamHEVC {
		if len(b) < 23 {
			return v, flvBadConfig
		}
		v.width = int(b[21]&3) + 1
		arrays = int(b[22])
		b = b[23:]
	} else {
		v.width = int(b[4]&3) + 1
		b = b[5:]
	}
	var sets byte
	for i := 0; i < arrays; i++ {
		if len(b) == 0 {
			return v, flvBadConfig
		}
		count := int(b[0])
		if kind == flvTSStreamHEVC {
			if len(b) < 3 {
				return v, flvBadConfig
			}
			count = int(binary.BigEndian.Uint16(b[1:]))
			b = b[3:]
		} else {
			if i == 0 {
				count &= 31
			}
			b = b[1:]
		}
		for range count {
			if len(b) < 2 {
				return v, flvBadConfig
			}
			n := int(binary.BigEndian.Uint16(b))
			b = b[2:]
			if n == 0 || n > len(b) {
				return v, flvBadConfig
			}
			nal := b[:n]
			b = b[n:]
			if kind == flvTSStreamHEVC {
				t := (nal[0] >> 1) & 63
				if t < 32 || t > 34 {
					continue
				}
				sets |= 1 << (t - 32)
			} else {
				if nal[0]&31 != byte(7+i) {
					return v, flvBadConfig
				}
				sets |= 1 << i
			}
			if kind == flvTSStreamHEVC && (nal[0]>>1)&63 == 33 || kind == flvTSStreamAVC && i == 0 {
				v.sps = bytes.Clone(nal)
			}
			v.params = append(v.params, flvAnnexBStartCode...)
			v.params = append(v.params, nal...)
		}
	}
	if sets&3 != 3 || kind == flvTSStreamHEVC && sets != 7 {
		return v, flvBadConfig
	}
	return v, nil
}

type flvFrame struct {
	video, key bool
	cts        int64
	data       []byte
}

func (s *flvStream) flvVideoTag(b []byte) (flvFrame, error) {
	var f flvFrame
	if len(b) > 0 && (b[0]>>4)&7 == 5 {
		return f, nil
	}
	if len(b) < 5 {
		return f, errors.New("flv: short video tag")
	}
	kind := byte(flvTSStreamAVC)
	packet := b[1]
	body := b[5:]
	cts := b[2:5]
	if b[0]&128 != 0 {
		switch string(b[1:5]) {
		case "avc1":
		case "hvc1", "hev1":
			kind = flvTSStreamHEVC
		default:
			return f, fmt.Errorf("flv: unsupported video %q", b[1:5])
		}
		packet = b[0] & 15
		if packet == 1 {
			if len(body) < 3 {
				return f, errors.New("flv: missing composition time")
			}
			cts, body = body[:3], body[3:]
		} else if packet == 3 {
			packet, cts = 1, nil
		} else if packet == 4 {
			return f, nil
		}
	} else {
		switch b[0] & 15 {
		case 7:
		case 12:
			kind = flvTSStreamHEVC
		default:
			return f, fmt.Errorf("flv: unsupported video codec %d", b[0]&15)
		}
	}
	switch packet {
	case 0:
		v, err := flvConfig(kind, body)
		if err != nil {
			return f, err
		}
		if s.video.kind != 0 && (s.video.kind != kind || s.video.width != v.width || !bytes.Equal(s.video.params, v.params) || s.live != nil && !bytes.Equal(s.video.config, v.config)) {
			if err := s.flvBreak(); err != nil {
				return f, err
			}
		}
		s.video = v
		return f, nil
	case 2:
		return f, nil
	case 1:
	default:
		return f, errors.New("flv: invalid video packet")
	}
	if s.video.kind != kind || len(body) == 0 {
		return f, errors.New("flv: missing video configuration or frame")
	}
	f.video = true
	if cts != nil {
		f.cts = int64(int8(cts[0]))<<16 | int64(cts[1])<<8 | int64(cts[2])
	}
	return s.flvNAL(f, body)
}

func (s *flvStream) flvNAL(f flvFrame, body []byte) (flvFrame, error) {
	kind := s.video.kind
	aud := flvH264AUD
	if kind == flvTSStreamHEVC {
		aud = flvH265AUD
	}
	// Confirm random access from the NAL type, even when FLV flags are wrong.
	// Reserve room before the sample so keyframes need no second copy.
	prefix := len(aud) + len(s.video.params)
	var payload []byte
	if s.live == nil {
		payload = make([]byte, prefix, prefix+len(body))
	} else {
		f.data = body
	}
	haveNAL := false
	for count := 0; len(body) > 0; count++ {
		if count >= 4096 || len(body) < s.video.width {
			return f, errors.New("flv: invalid NAL framing")
		}
		var size uint32
		for _, x := range body[:s.video.width] {
			size = size<<8 | uint32(x)
		}
		body = body[s.video.width:]
		if size == 0 || size > uint32(len(body)) {
			return f, errors.New("flv: invalid NAL size")
		}
		nal := body[:size]
		body = body[size:]
		if kind == flvTSStreamHEVC {
			t := (nal[0] >> 1) & 63
			if t == 35 {
				continue
			}
			f.key = f.key || t >= 16 && t <= 21
		} else {
			t := nal[0] & 31
			if t == 9 {
				continue
			}
			f.key = f.key || t == 5
		}
		haveNAL = true
		if s.live != nil {
			continue
		}
		payload = append(payload, flvAnnexBStartCode...)
		payload = append(payload, nal...)
	}
	if !haveNAL {
		return flvFrame{}, nil
	}
	if s.live != nil {
		return f, nil
	}
	if f.key {
		copy(payload[len(aud):], s.video.params)
	} else {
		payload = payload[len(s.video.params):]
	}
	copy(payload, aud)
	f.data = payload
	return f, nil
}

func (s *flvStream) flvAudioTag(b []byte) (flvFrame, error) {
	var f flvFrame
	if len(b) < 2 {
		return f, errors.New("flv: short audio tag")
	}
	switch b[0] >> 4 {
	case 2, 14:
		if len(b) < 5 || len(b) > 65528 || b[1] != 255 || b[2]&0xe0 != 0xe0 {
			return f, errors.New("flv: invalid MP3")
		}
		if s.live != nil {
			if err := s.liveMP3(b[1:]); err != nil {
				return f, err
			}
		}
		s.audio = flvTSStreamMP3
		f.data = b[1:]
	case 10:
		if b[1] == 0 {
			// FFmpeg may emit an empty sequence header before the real
			// AudioSpecificConfig when remuxing MPEG-TS. Keep any active track.
			if len(b) == 2 {
				return f, nil
			}
			if len(b) < 4 {
				return f, errors.New("flv: short AAC config")
			}
			profile, rate, ch := b[2]>>3, (b[2]&7)<<1|b[3]>>7, (b[3]>>3)&15
			if profile == 5 || profile == 29 {
				profile = 2
			}
			if profile < 1 || profile > 4 || rate > 12 || ch > 7 {
				return f, errors.New("flv: unsupported AAC config")
			}
			if s.live != nil {
				if len(b) > 98 {
					return f, errors.New("flv: oversized AAC config")
				}
				if err := s.liveAAC(b[2:]); err != nil {
					return f, err
				}
			}
			s.adts = [2]byte{(profile-1)<<6 | rate<<2 | ch>>2, ch << 6}
			s.audio = flvTSStreamAAC
			return f, nil
		}
		n := len(b) + 5
		if b[1] != 1 || s.audio != flvTSStreamAAC || n <= 7 || n > 8191 {
			return f, errors.New("flv: invalid AAC packet or missing config")
		}
		if s.live != nil {
			f.data = b[2:]
			return f, nil
		}
		f.data = make([]byte, n)
		copy(f.data, []byte{255, 241, s.adts[0], s.adts[1] | byte(n>>11), byte(n >> 3), byte(n<<5) | 31, 252})
		copy(f.data[7:], b[2:])
	default:
		return f, fmt.Errorf("flv: unsupported audio codec %d", b[0]>>4)
	}
	return f, nil
}
