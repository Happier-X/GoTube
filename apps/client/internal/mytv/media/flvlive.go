// Adapted from MyDouyin b832a7eb (Apache-2.0), flv_fmp4.go and ts_fmp4.go. See ../NOTICE.
package media

import "encoding/binary"

// FLVLiveAudio describes one elementary audio stream. The zero value omits it.
type FLVLiveAudio struct {
	Rate, Samples uint32
	channels      uint16
	asc           string
	oti           byte
}

func FLVLiveAAC(asc []byte) FLVLiveAudio {
	if len(asc) < 2 {
		return FLVLiveAudio{}
	}
	idx := (asc[0]&7)<<1 | asc[1]>>7
	if int(idx) >= len(aacSampleRates) {
		return FLVLiveAudio{}
	}
	ch := uint16(asc[1] >> 3 & 15)
	if ch == 7 {
		ch = 8
	}
	samples := uint32(aacFrameSamples)
	if asc[0]>>3 <= 4 && asc[1]&4 != 0 {
		samples = 960
	}
	return FLVLiveAudio{Rate: aacSampleRates[idx], Samples: samples, channels: ch, asc: string(asc)}
}

// FLVLiveMP3 returns the size of one complete Layer III frame, or zero
// when the tag needs the more permissive MPEG-TS path.
func FLVLiveMP3(b []byte) (FLVLiveAudio, int) {
	if len(b) < 4 || b[0] != 255 || b[1]&0xe6 != 0xe2 {
		return FLVLiveAudio{}, 0
	}
	ver, idx, br := b[1]>>3&3, b[2]>>2&3, b[2]>>4
	if ver == 1 || idx == 3 || br == 0 || br == 15 {
		return FLVLiveAudio{}, 0
	}
	a := FLVLiveAudio{Rate: [...]uint32{44100, 48000, 32000}[idx], Samples: 1152, channels: 2, oti: 0x6b}
	if b[3]>>6 == 3 {
		a.channels = 1
	}
	kbps := [...]uint32{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}[br]
	if ver != 3 {
		a.Rate /= 2
		if ver == 0 {
			a.Rate /= 2
		}
		a.Samples, a.oti = 576, 0x69
		kbps = [...]uint32{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160}[br]
	}
	n := int(a.Samples/8*kbps*1000/a.Rate) + int(b[2]>>1&1)
	if n > len(b) {
		return FLVLiveAudio{}, 0
	}
	return a, n
}

func FLVLiveInit(hevc bool, config, sps []byte, a FLVLiveAudio) ([]byte, error) {
	v := mkvTrack{mp4Codec: "avc1", codecPrivate: config}
	if hevc {
		v.mp4Codec = "hvc1"
	}
	// Retain the original decoder record even when display dimensions
	// cannot be derived from the optional SPS metadata.
	var dimensions mkvTrack
	if hevc {
		dimensions, _ = liveHEVC([3][]byte{1: sps})
	} else {
		dimensions, _ = liveAVC(sps, nil)
	}
	v.width, v.height = dimensions.width, dimensions.height
	var audio *mkvTrack
	if a.Rate != 0 {
		audio = &mkvTrack{mp4Codec: "mp4a", sampleRate: a.Rate, channels: a.channels, frameSamples: a.Samples, codecPrivate: []byte(a.asc)}
		if a.oti != 0 {
			// ES_Descriptor with no DecoderSpecificInfo for MPEG audio.
			audio.audioConfig = buildMP4FullBox("esds", 0, 0, []byte{3, 21, 0, 2, 0, 4, 13, a.oti, 0x15, 0, 0, 0, 0, 1, 0xf4, 0, 0, 1, 0xf4, 0, 6, 1, 2})
		}
	}
	return buildMKVInitMP4(v, audio)
}

// FLVLiveSample uses milliseconds for video DTS and signed composition time.
type FLVLiveSample struct {
	Data     []byte
	DTS, CTS int64
	Key      bool
}

// FLVLiveFragment uses the audio trex default unless a gap requires explicit
// durations in audio samples. Both data offsets are relative to this moof.
func FLVLiveFragment(seq uint32, v []FLVLiveSample, end int64, a [][]byte, audioBase uint64, durations []uint32) []byte {
	const ticks = mkvTimescale / 1000
	body := buildMP4FullBox("mfhd", 0, 0, uint32Bytes(seq))
	traf := func(id uint32, base uint64, version byte, flags uint32, run []byte) int {
		t := buildMP4FullBox("tfhd", 0, 0x020000, uint32Bytes(id))
		t = append(t, buildMP4FullBox("tfdt", 1, 0, uint64Bytes(base))...)
		offset := 8 + len(body) + 8 + len(t) + 12 + 4 // moof, traf, trun header and sample count
		t = append(t, buildMP4FullBox("trun", version, flags, run)...)
		body = append(body, buildMP4Box("traf", t)...)
		return offset
	}
	be := binary.BigEndian
	run := be.AppendUint32(uint32Bytes(uint32(len(v))), 0)
	size := 0
	for i, s := range v {
		next := end
		if i+1 < len(v) {
			next = v[i+1].DTS
		}
		flags := uint32(0x01010000)
		if s.Key {
			flags = 0x02000000
		}
		run = be.AppendUint32(run, uint32((next-s.DTS)*ticks))
		run = be.AppendUint32(run, uint32(len(s.Data)))
		run = be.AppendUint32(run, flags)
		run = be.AppendUint32(run, uint32(s.CTS*ticks))
		size += len(s.Data)
	}
	vo := traf(1, uint64(v[0].DTS*ticks), 1, 0xf01, run)
	videoBytes, ao := size, 0
	if len(a) > 0 {
		run = be.AppendUint32(uint32Bytes(uint32(len(a))), 0)
		flags := uint32(0x201)
		for i, b := range a {
			if len(durations) == len(a) {
				flags |= 0x100
				run = be.AppendUint32(run, durations[i])
			}
			run = be.AppendUint32(run, uint32(len(b)))
			size += len(b)
		}
		ao = traf(2, audioBase, 0, flags, run)
	}
	out := make([]byte, 0, len(body)+16+size)
	out = append(out, buildMP4Box("moof", body)...)
	be.PutUint32(out[vo:], uint32(len(out)+8))
	if ao != 0 {
		be.PutUint32(out[ao:], uint32(len(out)+8+videoBytes))
	}
	out = be.AppendUint32(out, uint32(size+8))
	out = append(out, "mdat"...)
	for _, s := range v {
		out = append(out, s.Data...)
	}
	for _, b := range a {
		out = append(out, b...)
	}
	return out
}
