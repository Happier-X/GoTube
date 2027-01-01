package mediarelay

// Adapted from build/mytv-audit16/internal/media/dash_ts.go. Keep PID
// continuity across segments, but transfer the entire output buffer to emit.
import "encoding/binary"

const (
	flvTSPacketSize = 188
	flvTSPIDPAT     = 0x0000
	flvTSPIDPMT     = 0x1000
	flvTSPIDVideo   = 0x0100
	flvTSPIDAudio   = 0x0101

	flvTSStreamAVC  = 0x1B
	flvTSStreamHEVC = 0x24
	flvTSStreamAAC  = 0x0F
	flvTSStreamMP3  = 0x03 // MPEG-1 audio, as FFmpeg marks MP3

	// Positive 90 kHz base offset (1.4 s, matching FFmpeg's mpegts muxdelay)
	// ensures DTS/PTS never underflow below zero after B-frame
	// composition offsets.
	flvTSBasePTS90k = int64(126000)
)

var (
	flvAnnexBStartCode = []byte{0x00, 0x00, 0x00, 0x01}
	flvH264AUD         = []byte{0x00, 0x00, 0x00, 0x01, 0x09, 0xF0}
	flvH265AUD         = []byte{0x00, 0x00, 0x00, 0x01, 0x46, 0x01, 0x50}
)

type flvTSMuxer struct {
	// Independently requested VOD segments start fresh counters on each PID.
	resetPID map[uint16]bool
	buf      []byte
	ccPAT    byte
	ccPMT    byte
	ccVideo  byte
	ccAudio  byte
	pcrLag   int64 // 90 kHz ticks the program clock runs behind the DTS
}

func (m *flvTSMuxer) flvWritePAT() {
	sec := []byte{
		0x00,       // table_id (PAT)
		0xB0, 0x0D, // section_syntax_indicator=1, length=13
		0x00, 0x01, // transport_stream_id=1
		0xC1,       // version=0, current_next=1
		0x00, 0x00, // section_number=0, last_section_number=0
		0x00, 0x01, // program_number=1
		0xE0 | byte(flvTSPIDPMT>>8), byte(flvTSPIDPMT & 0xFF),
	}
	crc := flvMpegTSCRC32(sec)
	sec = binary.BigEndian.AppendUint32(sec, crc)
	m.flvWritePSI(flvTSPIDPAT, &m.ccPAT, sec)
}

// flvWritePMT declares the streams and names the PID carrying the program clock.
func (m *flvTSMuxer) flvWritePMT(videoStreamType, audioStreamType byte) {
	pcrPID := uint16(flvTSPIDVideo)
	if videoStreamType == 0 {
		pcrPID = flvTSPIDAudio
	}
	body := []byte{
		0x00, 0x01, // program_number=1
		0xC1,       // version=0, current_next=1
		0x00, 0x00, // section_number, last_section_number
		0xE0 | byte(pcrPID>>8), byte(pcrPID),
		0xF0, 0x00, // program_info_length = 0
	}
	if videoStreamType != 0 {
		body = append(body, videoStreamType, 0xE0|byte(flvTSPIDVideo>>8), byte(flvTSPIDVideo&0xFF), 0xF0, 0x00)
	}
	if audioStreamType != 0 {
		body = append(body,
			audioStreamType,
			0xE0|byte(flvTSPIDAudio>>8), byte(flvTSPIDAudio&0xFF),
			0xF0, 0x00,
		)
	}
	secLen := len(body) + 4 // +4 for CRC32
	sec := make([]byte, 0, 3+secLen)
	sec = append(sec, 0x02, 0xB0|byte((secLen>>8)&0x0F), byte(secLen&0xFF))
	sec = append(sec, body...)
	crc := flvMpegTSCRC32(sec)
	sec = binary.BigEndian.AppendUint32(sec, crc)
	m.flvWritePSI(flvTSPIDPMT, &m.ccPMT, sec)
}

func (m *flvTSMuxer) flvWritePSI(pid uint16, cc *byte, section []byte) {
	var pkt [flvTSPacketSize]byte
	for i := range pkt {
		pkt[i] = 0xFF
	}
	pkt[0] = 0x47
	pkt[1] = 0x40 | byte((pid>>8)&0x1F) // PUSI=1
	pkt[2] = byte(pid & 0xFF)
	pkt[3] = 0x10 | (*cc & 0x0F)
	*cc = (*cc + 1) & 0x0F
	at := 4
	if m.resetPID[pid] {
		delete(m.resetPID, pid)
		pkt[3] |= 0x20
		pkt[4], pkt[5] = 1, 0x80 // discontinuity_indicator
		at += 2
	}
	pkt[at] = 0x00 // pointer_field = 0
	copy(pkt[at+1:], section)
	m.buf = append(m.buf, pkt[:]...)
}

func (m *flvTSMuxer) flvWriteVideoPES(pts, dts int64, isSync bool, payload []byte) {
	var hdr [19]byte
	hdr[0], hdr[1], hdr[2] = 0x00, 0x00, 0x01
	hdr[3] = 0xE0               // video stream_id
	hdr[4], hdr[5] = 0x00, 0x00 // unbounded PES length for video
	hdr[6] = 0x80
	var hdrLen int
	if pts == dts {
		hdr[7] = 0x80 // PTS only
		hdr[8] = 5
		flvEncodeTS90k(hdr[9:14], 0x02, pts)
		hdrLen = 14
	} else {
		hdr[7] = 0xC0 // PTS + DTS
		hdr[8] = 10
		flvEncodeTS90k(hdr[9:14], 0x03, pts)
		flvEncodeTS90k(hdr[14:19], 0x01, dts)
		hdrLen = 19
	}
	m.flvWritePESPackets(flvTSPIDVideo, &m.ccVideo, hdr[:hdrLen], payload, true, dts, isSync)
}

func (m *flvTSMuxer) flvWriteAudioPES(pts int64, payload []byte, withPCR bool) {
	var hdr [14]byte
	hdr[0], hdr[1], hdr[2] = 0x00, 0x00, 0x01
	hdr[3] = 0xC0 // audio stream_id
	pesLen := 3 + 5 + len(payload)
	if pesLen <= 0xFFFF {
		binary.BigEndian.PutUint16(hdr[4:6], uint16(pesLen))
	}
	hdr[6] = 0x80
	hdr[7] = 0x80 // PTS only
	hdr[8] = 5
	flvEncodeTS90k(hdr[9:14], 0x02, pts)
	m.flvWritePESPackets(flvTSPIDAudio, &m.ccAudio, hdr[:14], payload, withPCR, pts, false)
}

func (m *flvTSMuxer) flvWritePESPackets(pid uint16, cc *byte, pesHdr, payload []byte, withPCR bool, pcrBase int64, randomAccess bool) {
	total := len(pesHdr) + len(payload)
	offset := 0
	first := true

	for offset < total {
		var pkt [flvTSPacketSize]byte
		pkt[0] = 0x47
		pkt[1] = byte((pid >> 8) & 0x1F)
		if first {
			pkt[1] |= 0x40 // PUSI
		}
		pkt[2] = byte(pid & 0xFF)

		remaining := total - offset
		reset := first && m.resetPID[pid]
		if reset {
			delete(m.resetPID, pid)
		}
		if first && withPCR {
			// Adaptation field with 6-byte PCR: 1 (len) + 1 (flags) + 6 (PCR) = 8 bytes min.
			const minAdapt = 8
			maxPayload := flvTSPacketSize - 4 - minAdapt // 176 bytes
			take := min(remaining, maxPayload)
			pad := maxPayload - take
			adaptLen := 1 + 6 + pad

			pkt[3] = 0x30 | (*cc & 0x0F) // adaptation + payload
			pkt[4] = byte(adaptLen)
			var afFlags byte = 0x10 // PCR_flag
			if randomAccess {
				afFlags |= 0x40 // random_access_indicator
			}
			if reset {
				afFlags |= 0x80
			}
			pkt[5] = afFlags
			flvEncodePCR(pkt[6:12], pcrBase-m.pcrLag)
			for i := 0; i < pad; i++ {
				pkt[12+i] = 0xFF
			}
			flvCopyPESChunk(pkt[4+1+adaptLen:], pesHdr, payload, offset, take)
			offset += take
		} else if reset {
			take := min(remaining, flvTSPacketSize-6)
			pkt[3] = 0x30 | (*cc & 0x0F)
			pkt[4], pkt[5] = byte(flvTSPacketSize-5-take), 0x80
			for i := 6; i < flvTSPacketSize-take; i++ {
				pkt[i] = 0xff
			}
			flvCopyPESChunk(pkt[flvTSPacketSize-take:], pesHdr, payload, offset, take)
			offset += take
		} else if remaining >= flvTSPacketSize-4 {
			pkt[3] = 0x10 | (*cc & 0x0F) // payload only
			flvCopyPESChunk(pkt[4:], pesHdr, payload, offset, flvTSPacketSize-4)
			offset += flvTSPacketSize - 4
		} else {
			pad := (flvTSPacketSize - 4) - remaining
			pkt[3] = 0x30 | (*cc & 0x0F) // adaptation + payload
			if pad == 1 {
				pkt[4] = 0x00 // 1-byte adaptation field (length=0, no flags)
				flvCopyPESChunk(pkt[5:], pesHdr, payload, offset, remaining)
			} else {
				pkt[4] = byte(pad - 1)
				pkt[5] = 0x00 // no flags
				for i := 0; i < pad-2; i++ {
					pkt[6+i] = 0xFF
				}
				flvCopyPESChunk(pkt[4+pad:], pesHdr, payload, offset, remaining)
			}
			offset += remaining
		}

		*cc = (*cc + 1) & 0x0F
		first = false
		m.buf = append(m.buf, pkt[:]...)
	}
}

func flvCopyPESChunk(dst, pesHdr, payload []byte, offset, n int) {
	hdrLen := len(pesHdr)
	written := 0
	if offset < hdrLen {
		k := min(n, hdrLen-offset)
		copy(dst[:k], pesHdr[offset:offset+k])
		written += k
		offset += k
	}
	if written < n {
		pOff := offset - hdrLen
		copy(dst[written:n], payload[pOff:pOff+(n-written)])
	}
}

func flvEncodeTS90k(dst []byte, prefix byte, ts int64) {
	u := uint64(ts) & ((1 << 33) - 1)
	dst[0] = (prefix << 4) | byte(((u>>30)&0x07)<<1) | 0x01
	dst[1] = byte((u >> 22) & 0xFF)
	dst[2] = byte(((u>>15)&0x7F)<<1) | 0x01
	dst[3] = byte((u >> 7) & 0xFF)
	dst[4] = byte((u&0x7F)<<1) | 0x01
}

func flvEncodePCR(dst []byte, base int64) {
	u := uint64(base) & ((1 << 33) - 1)
	dst[0] = byte((u >> 25) & 0xFF)
	dst[1] = byte((u >> 17) & 0xFF)
	dst[2] = byte((u >> 9) & 0xFF)
	dst[3] = byte((u >> 1) & 0xFF)
	dst[4] = byte((u&0x01)<<7) | 0x7E // 6 reserved '1' bits + 1 bit ext high (0)
	dst[5] = 0x00
}

// flvMpegTSCRC32 computes the ISO/IEC 13818-1 CRC-32/MPEG-2 checksum
// (polynomial 0x04C11DB7, initial value 0xFFFFFFFF, no final reflection/XOR).
func flvMpegTSCRC32(data []byte) uint32 {
	var crc uint32 = 0xFFFFFFFF
	for _, b := range data {
		crc ^= uint32(b) << 24
		for range 8 {
			if crc&0x80000000 != 0 {
				crc = (crc << 1) ^ 0x04C11DB7
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}
