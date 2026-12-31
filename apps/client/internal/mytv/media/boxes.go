// Ported from MyDouyin ce63a428cf4f (Apache-2.0). GoTube selected MKV helpers. See ../NOTICE.
package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"net/http"
	"strings"
	"time"
)

const aacFrameSamples = 1024

// Do not log provider stream metadata.
func VideoDiagf(string, ...any) {}

var aacSampleRates = [...]uint32{
	96000, 88200, 64000, 48000, 44100, 32000, 24000, 22050,
	16000, 12000, 11025, 8000, 7350,
}

type videoColour struct {
	primaries, transfer, matrix uint16
	fullRange                   bool
}

func (c *videoColour) colrBox() []byte {
	if c == nil {
		return nil
	}
	var b [11]byte
	copy(b[:4], "nclx")
	binary.BigEndian.PutUint16(b[4:], c.primaries)
	binary.BigEndian.PutUint16(b[6:], c.transfer)
	binary.BigEndian.PutUint16(b[8:], c.matrix)
	if c.fullRange {
		b[10] = 0x80
	}
	return buildMP4Box("colr", b[:])
}

type bitReader struct {
	data   []byte
	bitPos int
}

func (br *bitReader) readBits(n int) (uint64, error) {
	if n == 0 {
		return 0, nil
	}
	if br.bitPos+n > len(br.data)*8 {
		return 0, io.ErrUnexpectedEOF
	}
	var val uint64
	for range n {
		byteIdx := br.bitPos >> 3
		bitIdx := 7 - (br.bitPos & 7)
		val = (val << 1) | uint64((br.data[byteIdx]>>bitIdx)&1)
		br.bitPos++
	}
	return val, nil
}

func (br *bitReader) skipBits(n int) error {
	if br.bitPos+n > len(br.data)*8 {
		return io.ErrUnexpectedEOF
	}
	br.bitPos += n
	return nil
}

type bitFields struct {
	br  bitReader
	err error
}

func (b *bitFields) u(n int) uint64 {
	if b.err != nil {
		return 0
	}
	v, err := b.br.readBits(n)
	b.err = err
	return v
}

func (b *bitFields) ue() uint64 {
	if b.err != nil {
		return 0
	}
	v, err := b.br.readUE()
	b.err = err
	return v
}

func (b *bitFields) skip(n int) {
	if b.err == nil {
		b.err = b.br.skipBits(n)
	}
}

func (br *bitReader) readUE() (uint64, error) {
	zeros := 0
	for {
		b, err := br.readBits(1)
		if err != nil {
			return 0, err
		}
		if b == 1 {
			break
		}
		zeros++
		if zeros > 31 {
			return 0, errors.New("media: invalid exp-golomb code in SPS")
		}
	}
	if zeros == 0 {
		return 0, nil
	}
	rest, err := br.readBits(zeros)
	if err != nil {
		return 0, err
	}
	return (1 << zeros) - 1 + rest, nil
}

var unityMatrix = [36]byte{
	0x00, 0x01, 0x00, 0x00, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0x00, 0x01, 0x00, 0x00, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0x40, 0x00, 0x00, 0x00,
}

func buildMVHD(timescale, nextTrackID uint32) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0))          // creation_time
	_ = binary.Write(&b, binary.BigEndian, uint32(0))          // modification_time
	_ = binary.Write(&b, binary.BigEndian, timescale)          // timescale
	_ = binary.Write(&b, binary.BigEndian, uint32(0))          // duration
	_ = binary.Write(&b, binary.BigEndian, uint32(0x00010000)) // rate 1.0
	_ = binary.Write(&b, binary.BigEndian, uint16(0x0100))     // volume 1.0
	b.Write(make([]byte, 10))                                  // reserved
	b.Write(unityMatrix[:])
	b.Write(make([]byte, 24)) // pre_defined
	_ = binary.Write(&b, binary.BigEndian, nextTrackID)
	return buildMP4FullBox("mvhd", 0, 0, b.Bytes())
}

func buildTKHD(trackID uint32, volume uint16, width, height uint16) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // creation_time
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // modification_time
	_ = binary.Write(&b, binary.BigEndian, trackID)
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // reserved
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // duration
	b.Write(make([]byte, 8))                          // reserved
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // layer
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // alternate_group
	_ = binary.Write(&b, binary.BigEndian, volume)
	_ = binary.Write(&b, binary.BigEndian, uint16(0)) // reserved
	b.Write(unityMatrix[:])
	_ = binary.Write(&b, binary.BigEndian, uint32(width)<<16)
	_ = binary.Write(&b, binary.BigEndian, uint32(height)<<16)
	return buildMP4FullBox("tkhd", 0, 3, b.Bytes()) // flags = track_enabled | track_in_movie
}

func buildMDHD(timescale uint32) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0))
	_ = binary.Write(&b, binary.BigEndian, uint32(0))
	_ = binary.Write(&b, binary.BigEndian, timescale)
	_ = binary.Write(&b, binary.BigEndian, uint32(0))
	_ = binary.Write(&b, binary.BigEndian, uint16(0x55C4)) // "und"
	_ = binary.Write(&b, binary.BigEndian, uint16(0))
	return buildMP4FullBox("mdhd", 0, 0, b.Bytes())
}

func buildHDLR(handlerType, name string) []byte {
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(0)) // pre_defined
	b.WriteString(handlerType)
	b.Write(make([]byte, 12)) // reserved
	b.WriteString(name)
	b.WriteByte(0)
	return buildMP4FullBox("hdlr", 0, 0, b.Bytes())
}

func buildDINF() []byte {
	urlBox := buildMP4FullBox("url ", 0, 1, nil)
	var dref bytes.Buffer
	_ = binary.Write(&dref, binary.BigEndian, uint32(1))
	dref.Write(urlBox)
	return buildMP4Box("dinf", buildMP4FullBox("dref", 0, 0, dref.Bytes()))
}

func buildEmptySampleTables(sampleEntry []byte) []byte {
	var stsd bytes.Buffer
	_ = binary.Write(&stsd, binary.BigEndian, uint32(1))
	stsd.Write(sampleEntry)

	var stbl bytes.Buffer
	stbl.Write(buildMP4FullBox("stsd", 0, 0, stsd.Bytes()))
	stbl.Write(buildMP4FullBox("stts", 0, 0, uint32Bytes(0)))
	stbl.Write(buildMP4FullBox("stsc", 0, 0, uint32Bytes(0)))
	stbl.Write(buildMP4FullBox("stsz", 0, 0, make([]byte, 8)))
	stbl.Write(buildMP4FullBox("stco", 0, 0, uint32Bytes(0)))
	return buildMP4Box("stbl", stbl.Bytes())
}

func buildVideoTrak(trackID, timescale uint32, fourCC string, width, height uint16, boxes ...[]byte) []byte {
	var hvc1 bytes.Buffer
	hvc1.Write(make([]byte, 6))                          // reserved
	_ = binary.Write(&hvc1, binary.BigEndian, uint16(1)) // data_reference_index
	hvc1.Write(make([]byte, 16))                         // pre_defined + reserved
	_ = binary.Write(&hvc1, binary.BigEndian, width)
	_ = binary.Write(&hvc1, binary.BigEndian, height)
	_ = binary.Write(&hvc1, binary.BigEndian, uint32(0x00480000)) // horizresolution 72 dpi
	_ = binary.Write(&hvc1, binary.BigEndian, uint32(0x00480000)) // vertresolution 72 dpi
	_ = binary.Write(&hvc1, binary.BigEndian, uint32(0))          // reserved
	_ = binary.Write(&hvc1, binary.BigEndian, uint16(1))          // frame_count
	hvc1.Write(make([]byte, 32))                                  // compressorname
	_ = binary.Write(&hvc1, binary.BigEndian, uint16(0x0018))     // depth
	_ = binary.Write(&hvc1, binary.BigEndian, uint16(0xFFFF))     // pre_defined = -1
	for _, b := range boxes {
		hvc1.Write(b)
	}

	var minf bytes.Buffer
	minf.Write(buildMP4FullBox("vmhd", 0, 1, make([]byte, 8)))
	minf.Write(buildDINF())
	minf.Write(buildEmptySampleTables(buildMP4Box(fourCC, hvc1.Bytes())))

	var mdia bytes.Buffer
	mdia.Write(buildMDHD(timescale))
	mdia.Write(buildHDLR("vide", "VideoHandler"))
	mdia.Write(buildMP4Box("minf", minf.Bytes()))

	var trak bytes.Buffer
	trak.Write(buildTKHD(trackID, 0, width, height))
	trak.Write(buildMP4Box("mdia", mdia.Bytes()))
	return buildMP4Box("trak", trak.Bytes())
}

func buildTREX(trackID, defaultDur, defaultSize, defaultFlags uint32) []byte {
	var b [20]byte
	binary.BigEndian.PutUint32(b[0:4], trackID)
	binary.BigEndian.PutUint32(b[4:8], 1) // default_sample_description_index
	binary.BigEndian.PutUint32(b[8:12], defaultDur)
	binary.BigEndian.PutUint32(b[12:16], defaultSize)
	binary.BigEndian.PutUint32(b[16:20], defaultFlags)
	return buildMP4FullBox("trex", 0, 0, b[:])
}

func buildMP4Box(typ string, payload []byte) []byte {
	out := make([]byte, 8+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], typ)
	copy(out[8:], payload)
	return out
}

func buildMP4FullBox(typ string, version byte, flags uint32, payload []byte) []byte {
	out := make([]byte, 12+len(payload))
	binary.BigEndian.PutUint32(out[0:4], uint32(len(out)))
	copy(out[4:8], typ)
	out[8] = version
	out[9] = byte(flags >> 16)
	out[10] = byte(flags >> 8)
	out[11] = byte(flags)
	copy(out[12:], payload)
	return out
}

func uint32Bytes(v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return b[:]
}

func uint64Bytes(v uint64) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], v)
	return b[:]
}

func serveBytesWithRange(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}
func hevcCodecSuffix(c []byte) string {
	var b strings.Builder
	if space := c[1] >> 6; space > 0 {
		b.WriteByte('A' + space - 1)
	}
	tier := "L"
	if c[1]&0x20 != 0 {
		tier = "H"
	}
	fmt.Fprintf(&b, "%d.%X.%s%d", c[1]&0x1f, bits.Reverse32(binary.BigEndian.Uint32(c[2:6])), tier, c[12])
	cons := c[6:12]
	n := len(cons)
	for n > 0 && cons[n-1] == 0 {
		n--
	}
	for _, x := range cons[:n] {
		fmt.Fprintf(&b, ".%X", x)
	}
	return b.String()
}

const (
	hevcLevel51         = 153 // general_level_idc of Level 5.1
	hevcLevel4MaxLumaPs = 2228224
)

// lowerHEVCLevel declares cfg, the HEVCDecoderConfigurationRecord of a w×h
// stream, and the VPS and SPS in it, Level 5.1 where they declare more and
// the picture fits it.
func lowerHEVCLevel(cfg []byte, w, h int) {
	if len(cfg) < 23 || cfg[12] <= hevcLevel51 || w <= 0 || h <= 0 || w*h > hevcLevel4MaxLumaPs {
		return
	}
	cfg[12] = hevcLevel51
	p := 23
	for range cfg[22] {
		if p+3 > len(cfg) {
			return
		}
		typ := cfg[p] & 0x3f
		n := int(binary.BigEndian.Uint16(cfg[p+1:]))
		p += 3
		for range n {
			if p+2 > len(cfg) {
				return
			}
			size := int(binary.BigEndian.Uint16(cfg[p:]))
			p += 2
			if p+size > len(cfg) {
				return
			}
			lowerNALLevel(cfg[p:p+size], typ)
			p += size
		}
	}
}

// lowerNALLevel declares nal, a VPS or SPS, Level 5.1 where it declares
// more. general_level_idc follows the 2-byte NAL header, the VPS's 4 bytes
// or the SPS's 1 byte of fields before profile_tier_level, and the general
// profile's 11.
func lowerNALLevel(nal []byte, typ byte) {
	var at int
	switch typ {
	case 32: // VPS
		at = 2 + 4 + 11
	case 33: // SPS
		at = 2 + 1 + 11
	default:
		return
	}
	if i := rbspByte(nal, at); i >= 0 && nal[i] > hevcLevel51 {
		nal[i] = hevcLevel51
	}
}

// hevcSample identifies a length-prefixed sample whose configuration was lowered.
// The NAL length field is one to four bytes, as specified by its hvcC.
func rbspByte(nal []byte, n int) int {
	zeros := 0
	for i, b := range nal {
		if zeros >= 2 && b == 3 {
			zeros = 0
			continue
		}
		if n == 0 {
			return i
		}
		n--
		if b == 0 {
			zeros++
		} else {
			zeros = 0
		}
	}
	return -1
}
