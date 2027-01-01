// Adapted from MyDouyin b832a7eb (Apache-2.0). GoTube live parameter sets.
// See ../NOTICE.
package media

import (
	"bytes"
	"encoding/binary"
)

func liveRBSP(b []byte) []byte {
	return bytes.ReplaceAll(b, []byte{0, 0, 3}, []byte{0, 0})
}

// TSLiveRecovery accepts recovery_frame_cnt == ue(0) only. The SEI
// payload may contain other messages before the recovery point.
func TSLiveRecovery(b []byte) bool {
	if len(b) > 65536 {
		return false
	}
	b = liveRBSP(b)
	read := func() int {
		n := 0
		for len(b) > 0 {
			x := b[0]
			b = b[1:]
			n += int(x)
			if x != 255 {
				return n
			}
		}
		return -1
	}
	for len(b) > 1 {
		kind, n := read(), read()
		if n < 0 || n >= len(b) {
			return false
		}
		if kind == 6 && n > 0 && b[0]&128 != 0 {
			return true
		}
		b = b[n:]
	}
	return false
}

func liveNAL(dst, nal []byte) []byte {
	return append(binary.BigEndian.AppendUint16(dst, uint16(len(nal))), nal...)
}

func liveVideoTrack(codec string, cfg []byte, w, h uint64) (mkvTrack, bool) {
	if w == 0 || h == 0 || w > 65535 || h > 65535 {
		return mkvTrack{}, false
	}
	return mkvTrack{mp4Codec: codec, codecPrivate: cfg, width: uint16(w), height: uint16(h)}, true
}

// FLV already carries its decoder record, so it supplies just the SPS for
// dimensions. TS supplies all parameter sets and needs a decoder record too.
func liveHEVC(p [3][]byte) (mkvTrack, bool) {
	if len(p[1]) < 2 {
		return mkvTrack{}, false
	}
	rb := liveRBSP(p[1][2:])
	if len(rb) < 13 {
		return mkvTrack{}, false
	}
	b := bitFields{br: bitReader{data: rb}}
	b.skip(4)
	layers, nested := b.u(3), b.u(1)
	b.skip(96) // general profile, compatibility, constraints and level
	var skip int
	for range layers {
		skip += int(88*b.u(1) + 8*b.u(1))
	}
	if layers != 0 {
		b.skip(int(8-layers)*2 + skip)
	}
	b.ue()
	chroma := b.ue()
	separate := chroma == 3 && b.u(1) != 0
	w, h := b.ue(), b.ue()
	if b.u(1) != 0 {
		x, y := uint64(1), uint64(1)
		if !separate && (chroma == 1 || chroma == 2) {
			x = 2
		}
		if chroma == 1 {
			y = 2
		}
		w -= x * (b.ue() + b.ue())
		h -= y * (b.ue() + b.ue())
	}
	l, c := b.ue(), b.ue()
	if b.err != nil || layers > 6 || chroma > 3 || l > 7 || c > 7 {
		return mkvTrack{}, false
	}
	if p[0] == nil {
		return liveVideoTrack("hvc1", nil, w, h)
	}
	cfg := append([]byte{1}, rb[1:13]...)
	cfg = append(cfg, 0xf0, 0, 0xfc, 0xfc|byte(chroma), 0xf8|byte(l), 0xf8|byte(c), 0, 0, byte((layers+1)<<3|nested<<2|3), 3)
	for i, n := range p {
		cfg = liveNAL(append(cfg, 0xa0+byte(i), 0, 1), n)
	}
	return liveVideoTrack("hvc1", cfg, w, h)
}

func liveAVC(sps, pps []byte) (mkvTrack, bool) {
	if len(sps) < 5 {
		return mkvTrack{}, false
	}
	b := bitFields{br: bitReader{data: liveRBSP(sps[1:])}}
	b.skip(24)
	b.ue()
	var cfg []byte
	if pps != nil {
		cfg = liveNAL([]byte{1, sps[1], sps[2], sps[3], 255, 225}, sps)
		cfg = liveNAL(append(cfg, 1), pps)
	}
	chroma := uint64(1)
	switch sps[1] {
	case 100, 110, 122, 244, 44, 83, 86, 118, 128, 138, 139, 134, 135:
		chroma = b.ue()
		if chroma == 3 {
			b.skip(1)
		}
		l, c := b.ue(), b.ue()
		if chroma > 3 || l > 7 || c > 7 {
			return mkvTrack{}, false
		}
		if cfg != nil {
			cfg = append(cfg, 252|byte(chroma), 248|byte(l), 248|byte(c), 0)
		}
		b.skip(1)
		if b.u(1) != 0 {
			lists := 8
			if chroma == 3 {
				lists = 12
			}
			for i := range lists {
				if b.u(1) == 0 {
					continue
				}
				size := 16
				if i >= 6 {
					size = 64
				}
				scale := int64(8)
				for range size {
					delta := int64(b.ue())
					if delta%2 == 0 {
						delta = -delta
					}
					scale = (scale + (delta+1)>>1) & 255
					if scale == 0 {
						break
					}
				}
			}
		}
	}
	b.ue()
	switch b.ue() {
	case 0:
		b.ue()
	case 1:
		b.skip(1)
		b.ue()
		b.ue()
		n := b.ue()
		if n > 255 {
			return mkvTrack{}, false
		}
		for range n {
			b.ue()
		}
	case 2:
	default:
		return mkvTrack{}, false
	}
	b.ue()
	b.skip(1)
	w, h := 16*(b.ue()+1), 16*(b.ue()+1)
	fields := 2 - b.u(1)
	if fields == 2 {
		b.skip(1)
	}
	h *= fields
	b.skip(1)
	if b.u(1) != 0 {
		x, y := uint64(1), fields
		if chroma == 1 || chroma == 2 {
			x = 2
		}
		if chroma == 1 {
			y *= 2
		}
		w -= x * (b.ue() + b.ue())
		h -= y * (b.ue() + b.ue())
	}
	if b.err != nil {
		return mkvTrack{}, false
	}
	return liveVideoTrack("avc1", cfg, w, h)
}
