// Adapted from MyDouyin b832a7eb (Apache-2.0). GoTube continuous TS to fMP4.
// See ../NOTICE.
package media

import (
	"bytes"
	"encoding/binary"
)

// TSLiveMux holds one bounded random-access segment. Input timestamps
// use the MPEG 90 kHz clock. A rejected sample requests native TS fallback.
type TSLiveMux struct {
	HEVC, HasAudio bool
	Start          int64
	params         [3][]byte
	video, audio   liveRun
	track          *mkvTrack
}

type liveRun struct {
	base, last    int64
	count         int
	entries, data []byte
}

func liveDelta(a, b int64) int64 { return (a-b+1<<32)&(1<<33-1) - 1<<32 }

func (m *TSLiveMux) Video(b []byte, pts, dts int64) bool {
	r := &m.video
	if r.count >= 4096 {
		return false
	}
	dts = m.Start + liveDelta(dts, m.Start)
	if r.count == 0 {
		r.base = dts
	} else {
		if dts <= r.last || dts-r.last > 15*90000 {
			return false
		}
		binary.BigEndian.PutUint32(r.entries[len(r.entries)-16:], uint32(dts-r.last))
	}
	before := len(r.data)
	key, slice, recovery := false, false, false
	marker := []byte{0, 0, 1}
	_, b, _ = bytes.Cut(b, marker)
	for len(b) > 0 {
		nal, rest, _ := bytes.Cut(b, marker)
		b = rest
		nal = bytes.TrimRight(nal, "\x00")
		if len(nal) < 2 {
			continue
		}
		param := -1
		if m.HEVC {
			t := nal[0] >> 1 & 63
			switch {
			case t == 35:
				continue
			case t >= 32 && t <= 34:
				param = int(t) - 32
			case t <= 31:
				slice = true
				key = key || t >= 16 && t <= 21
			}
		} else {
			switch t := nal[0] & 31; t {
			case 9:
				continue
			case 7, 8:
				param = int(t) - 6
			case 6:
				recovery = recovery || TSLiveRecovery(nal[1:])
			case 1, 2, 5:
				slice = true
				key = key || t == 5 || recovery
			}
		}
		if param >= 0 {
			if len(nal) > 65535 {
				return false
			}
			if old := m.params[param]; old == nil {
				m.params[param] = bytes.Clone(nal)
			} else if !bytes.Equal(old, nal) {
				return false
			}
			continue
		}
		r.data = append(binary.BigEndian.AppendUint32(r.data, uint32(len(nal))), nal...)
	}
	if !slice || (r.count == 0 && !key) {
		return false
	}
	flags := uint32(0x01010000)
	if key {
		flags = 0x02000000
	}
	for _, v := range []uint32{0, uint32(len(r.data) - before), flags, uint32(liveDelta(pts, dts))} {
		r.entries = binary.BigEndian.AppendUint32(r.entries, v)
	}
	r.last = dts
	r.count++
	return true
}

func (m *TSLiveMux) Audio(b []byte, pts, _ int64) bool {
	rates := [...]uint32{96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050, 16000, 12000, 11025, 8000, 7350}
	r := &m.audio
	for len(b) > 0 {
		if len(b) < 7 || b[0] != 255 || b[1]&0xf6 != 0xf0 || b[6]&3 != 0 || r.count >= 8192 {
			return false
		}
		header := 7
		if b[1]&1 == 0 {
			header = 9
		}
		n := int(b[3]&3)<<11 | int(b[4])<<3 | int(b[5]>>5)
		index := b[2] >> 2 & 15
		channels := (b[2]&1)<<2 | b[3]>>6
		if n <= header || n > len(b) || int(index) >= len(rates) || channels == 0 || rates[index] > 65535 {
			return false
		}
		asc := []byte{(b[2]>>6+1)<<3 | index>>1, index<<7 | channels<<3}
		if m.track == nil {
			if channels == 7 {
				channels = 8
			}
			m.track = &mkvTrack{mp4Codec: "mp4a", codecPrivate: asc, sampleRate: rates[index], channels: uint16(channels)}
			r.base = ((m.Start+liveDelta(pts, m.Start))*int64(rates[index]) + 45000) / 90000
		} else if !bytes.Equal(asc, m.track.codecPrivate) {
			return false
		}
		r.entries = binary.BigEndian.AppendUint32(r.entries, uint32(n-header))
		r.data = append(r.data, b[header:n]...)
		r.count++
		b = b[n:]
	}
	return true
}

// Fragment returns an immutable init and a self-contained moof+mdat.
// The next DTS determines all but the final sample duration.
func (m *TSLiveMux) Fragment(seq uint32, ticks int64) ([]byte, []byte) {
	v, a := &m.video, &m.audio
	p := m.params
	if v.count == 0 || (m.HasAudio && a.count == 0) || len(p[1]) < 2 || len(p[2]) == 0 || (m.HEVC && len(p[0]) == 0) {
		return nil, nil
	}
	var track mkvTrack
	var ok bool
	if m.HEVC {
		track, ok = liveHEVC(p)
	} else {
		track, ok = liveAVC(p[1], p[2])
	}
	if !ok {
		return nil, nil
	}
	init, err := buildMKVInitMP4(track, m.track)
	if err != nil {
		return nil, nil
	}
	last := ticks - (v.last - v.base)
	if last <= 0 || last > 15*90000 {
		return nil, nil
	}
	binary.BigEndian.PutUint32(v.entries[len(v.entries)-16:], uint32(last))
	moof := func(offset uint32) []byte {
		body := buildMP4FullBox("mfhd", 0, 0, uint32Bytes(seq))
		body = append(body, v.traf(1, offset, 0xf01)...)
		if a.count > 0 {
			body = append(body, a.traf(2, offset+uint32(len(v.data)), 0x201)...)
		}
		return buildMP4Box("moof", body)
	}
	head := moof(uint32(len(moof(0)) + 8))
	size := 8 + len(v.data) + len(a.data)
	out := make([]byte, 0, len(head)+size)
	out = append(out, head...)
	out = binary.BigEndian.AppendUint32(out, uint32(size))
	out = append(out, "mdat"...)
	out = append(out, v.data...)
	return init, append(out, a.data...)
}

func (r *liveRun) traf(id, off, flags uint32) []byte {
	body := buildMP4FullBox("tfhd", 0, 0x020000, uint32Bytes(id))
	body = append(body, buildMP4FullBox("tfdt", 1, 0, uint64Bytes(uint64(max(0, r.base))))...)
	trun := binary.BigEndian.AppendUint32(uint32Bytes(uint32(r.count)), off)
	body = append(body, buildMP4FullBox("trun", 1, flags, append(trun, r.entries...))...)
	return buildMP4Box("traf", body)
}
