// Ported from MyDouyin ce63a428cf4f (Apache-2.0). Selected MKV tests, see ../NOTICE.
package media

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestEBMLPrimitives(t *testing.T) {
	t.Parallel()
	// Element IDs (1..4 bytes)
	idCases := []struct {
		raw  []byte
		want uint32
		n    int
	}{
		{[]byte{0xA3}, 0xA3, 1},
		{[]byte{0x53, 0xAB}, 0x53AB, 2},
		{[]byte{0x2A, 0xD7, 0xB1}, 0x2AD7B1, 3},
		{[]byte{0x1A, 0x45, 0xDF, 0xA3}, 0x1A45DFA3, 4},
		{[]byte{0x18, 0x53, 0x80, 0x67}, 0x18538067, 4},
	}
	for _, tc := range idCases {
		got, n, ok := readEBMLID(tc.raw)
		if !ok || got != tc.want || n != tc.n {
			t.Fatalf("readEBMLID(%x) = (0x%X, %d, %v), want (0x%X, %d, true)", tc.raw, got, n, ok, tc.want, tc.n)
		}
	}

	// VINT sizes including unknown-size markers
	vintCases := []struct {
		raw     []byte
		want    uint64
		n       int
		unknown bool
	}{
		{[]byte{0x85}, 5, 1, false},
		{[]byte{0xFF}, 0x7F, 1, true},
		{[]byte{0x40, 0x80}, 128, 2, false},
		{[]byte{0x7F, 0xFF}, 0x3FFF, 2, true},
		{[]byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, (1 << 56) - 1, 8, true},
	}
	for _, tc := range vintCases {
		got, n, unk, ok := readEBMLVINT(tc.raw)
		if !ok || got != tc.want || n != tc.n || unk != tc.unknown {
			t.Fatalf("readEBMLVINT(%x) = (%d, %d, unk=%v, ok=%v), want (%d, %d, unk=%v, true)",
				tc.raw, got, n, unk, ok, tc.want, tc.n, tc.unknown)
		}
	}

	// Signed VINT (1-byte bias = 63)
	sv, n, ok := readEBMLSignedVINT([]byte{0x80 | 63})
	if !ok || n != 1 || sv != 0 {
		t.Fatalf("signed VINT 0: got (%d, %d, %v)", sv, n, ok)
	}
	sv, n, ok = readEBMLSignedVINT([]byte{0x80 | 53})
	if !ok || n != 1 || sv != -10 {
		t.Fatalf("signed VINT -10: got (%d, %d, %v)", sv, n, ok)
	}
	sv, n, ok = readEBMLSignedVINT([]byte{0x80 | 73})
	if !ok || n != 1 || sv != 10 {
		t.Fatalf("signed VINT +10: got (%d, %d, %v)", sv, n, ok)
	}
}

func TestSplitMKVLacedFrames(t *testing.T) {
	t.Parallel()
	// 0: No lacing
	frames := splitMKVLacedFrames([]byte{1, 2, 3, 4}, 0)
	if len(frames) != 1 || !bytes.Equal(frames[0], []byte{1, 2, 3, 4}) {
		t.Fatalf("no lacing: got %v", frames)
	}

	// 1: Xiph lacing (3 frames: 260 bytes [0xFF, 0x05], 2 bytes [0x02], 3 bytes remainder)
	var xiph bytes.Buffer
	xiph.WriteByte(2) // numFrames - 1 = 2 -> 3 frames
	xiph.Write([]byte{0xFF, 0x05, 0x02})
	f0 := bytes.Repeat([]byte{'A'}, 260)
	f1 := []byte{'B', 'B'}
	f2 := []byte{'C', 'C', 'C'}
	xiph.Write(f0)
	xiph.Write(f1)
	xiph.Write(f2)
	frames = splitMKVLacedFrames(xiph.Bytes(), 1)
	if len(frames) != 3 || !bytes.Equal(frames[0], f0) || !bytes.Equal(frames[1], f1) || !bytes.Equal(frames[2], f2) {
		t.Fatalf("xiph lacing mismatch: lens=%d,%d,%d", len(frames[0]), len(frames[1]), len(frames[2]))
	}

	// 2: Fixed-size lacing (3 frames of 4 bytes each)
	fixed := append([]byte{2}, []byte("AAAABBBBCCCC")...)
	frames = splitMKVLacedFrames(fixed, 2)
	if len(frames) != 3 || string(frames[0]) != "AAAA" || string(frames[1]) != "BBBB" || string(frames[2]) != "CCCC" {
		t.Fatalf("fixed lacing mismatch: %v", frames)
	}

	// 3: EBML lacing (3 frames: 5, 3 [delta -2], 4 [remainder])
	var ebml bytes.Buffer
	ebml.WriteByte(2)         // 3 frames
	ebml.WriteByte(0x80 | 5)  // first size = 5
	ebml.WriteByte(0x80 | 61) // signed delta = 61 - 63 = -2 -> size = 3
	ebml.WriteString("12345abcWXYZ")
	frames = splitMKVLacedFrames(ebml.Bytes(), 3)
	if len(frames) != 3 || string(frames[0]) != "12345" || string(frames[1]) != "abc" || string(frames[2]) != "WXYZ" {
		t.Fatalf("ebml lacing mismatch: %q %q %q", frames[0], frames[1], frames[2])
	}
}

func encodeTestEBML(id uint32, payload []byte) []byte {
	var idBytes []byte
	switch {
	case id <= 0xFF:
		idBytes = []byte{byte(id)}
	case id <= 0xFFFF:
		idBytes = []byte{byte(id >> 8), byte(id)}
	case id <= 0xFFFFFF:
		idBytes = []byte{byte(id >> 16), byte(id >> 8), byte(id)}
	default:
		idBytes = []byte{byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)}
	}
	sz := len(payload)
	var szBytes []byte
	switch {
	case sz < 0x7F:
		szBytes = []byte{0x80 | byte(sz)}
	case sz < 0x3FFF:
		szBytes = []byte{0x40 | byte(sz>>8), byte(sz)}
	default:
		szBytes = []byte{0x20 | byte(sz>>16), byte(sz >> 8), byte(sz)}
	}
	out := make([]byte, 0, len(idBytes)+len(szBytes)+len(payload))
	out = append(out, idBytes...)
	out = append(out, szBytes...)
	out = append(out, payload...)
	return out
}

func TestParseMKVMetadataAndTrackSelection(t *testing.T) {
	t.Parallel()
	// Build SeekHead pointing to Cues at relative offset 100000.
	seekEntry := append(
		encodeTestEBML(ebmlIDSeekID, []byte{0x1C, 0x53, 0xBB, 0x6B}),
		encodeTestEBML(ebmlIDSeekPos, []byte{0x01, 0x86, 0xA0})..., // 100000
	)
	seekHead := encodeTestEBML(ebmlIDSeek, seekEntry)
	positions := make(map[uint32]int64)
	var extra []int64
	parseMKVSeekHead(seekHead, 48, positions, &extra)
	if positions[ebmlIDCues] != 100048 {
		t.Fatalf("Cues offset = %d, want 100048", positions[ebmlIDCues])
	}

	// Build Info with TimestampScale=1000000 and Duration=12500.0 (12.5s).
	var durBytes [4]byte
	binary.BigEndian.PutUint32(durBytes[:], 0x46435000) // float32(12500.0)
	infoPayload := append(
		encodeTestEBML(ebmlIDTimestampScale, []byte{0x0F, 0x42, 0x40}),
		encodeTestEBML(ebmlIDDuration, durBytes[:])...,
	)
	tsScale, dur := parseMKVInfo(infoPayload)
	if tsScale != 1_000_000 || dur != 12500.0 {
		t.Fatalf("parseMKVInfo = (%d, %v), want (1000000, 12500)", tsScale, dur)
	}

	// Build Tracks: MJPEG cover (ignored) + HEVC primary + DTS audio (ignored) + AAC audio + UTF-8 subtitle (ignored).
	coverTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{1}),
		encodeTestEBML(ebmlIDTrackType, []byte{1}),
		encodeTestEBML(ebmlIDCodecID, []byte("V_MJPEG")),
	}, nil))

	colourBox := encodeTestEBML(ebmlIDColour, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDColourPrimaries, []byte{9}),    // BT.2020
		encodeTestEBML(ebmlIDTransferChar, []byte{16}),      // PQ
		encodeTestEBML(ebmlIDMatrixCoefficients, []byte{9}), // BT.2020nc
	}, nil))
	videoBox := encodeTestEBML(ebmlIDVideo, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDPixelWidth, []byte{0x0F, 0x00}),  // 3840
		encodeTestEBML(ebmlIDPixelHeight, []byte{0x08, 0x70}), // 2160
		colourBox,
	}, nil))
	hevcTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{2}),
		encodeTestEBML(ebmlIDTrackType, []byte{1}),
		encodeTestEBML(ebmlIDCodecID, []byte("V_MPEGH/ISO/HEVC")),
		encodeTestEBML(ebmlIDCodecPrivate, make([]byte, 24)),
		videoBox,
	}, nil))

	dtsTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{3}),
		encodeTestEBML(ebmlIDTrackType, []byte{2}),
		encodeTestEBML(ebmlIDCodecID, []byte("A_DTS")),
	}, nil))

	var srBytes [4]byte
	binary.BigEndian.PutUint32(srBytes[:], 0x473B8000) // float32(48000.0)
	audioBox := encodeTestEBML(ebmlIDAudio, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDSamplingFreq, srBytes[:]),
		encodeTestEBML(ebmlIDChannels, []byte{2}),
	}, nil))
	aacTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{4}),
		encodeTestEBML(ebmlIDTrackType, []byte{2}),
		encodeTestEBML(ebmlIDCodecID, []byte("A_AAC")),
		encodeTestEBML(ebmlIDCodecPrivate, []byte{0x11, 0x90}),
		audioBox,
	}, nil))

	subTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{5}),
		encodeTestEBML(ebmlIDTrackType, []byte{17}),
		encodeTestEBML(ebmlIDCodecID, []byte("S_TEXT/UTF8")),
	}, nil))

	tracksPayload := bytes.Join([][]byte{coverTrack, hevcTrack, dtsTrack, aacTrack, subTrack}, nil)
	tracks := parseMKVTracks(tracksPayload)
	v, a, err := selectMKVTracks(tracks)
	if err != nil {
		t.Fatalf("selectMKVTracks: %v", err)
	}
	if v.number != 2 || v.mp4Codec != "hvc1" || v.width != 3840 || v.height != 2160 || v.colour == nil || v.colour.transfer != 16 {
		t.Fatalf("unexpected selected video track: %+v", v)
	}
	if a == nil || a.number != 4 || a.mp4Codec != "mp4a" || a.sampleRate != 48000 || a.channels != 2 {
		t.Fatalf("unexpected selected audio track: %+v", a)
	}

	initMP4, err := buildMKVInitMP4(v, a)
	if err != nil {
		t.Fatalf("buildMKVInitMP4: %v", err)
	}
	if !bytes.Contains(initMP4, []byte("hvc1")) || !bytes.Contains(initMP4, []byte("hvcC")) || !bytes.Contains(initMP4, []byte("colr")) {
		t.Fatal("init.mp4 missing hvc1/hvcC/colr")
	}
	if !bytes.Contains(initMP4, []byte("mp4a")) || !bytes.Contains(initMP4, []byte("esds")) {
		t.Fatal("init.mp4 missing mp4a/esds")
	}
}
