// Adapted from MyDouyin ce63a428cf4f (Apache-2.0). See ../NOTICE.
package media

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"image/color"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testMKVTrack(number, trackType byte, codecID string, codecPrivate []byte, more ...[]byte) []byte {
	kids := [][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{number}),
		encodeTestEBML(ebmlIDTrackType, []byte{trackType}),
		encodeTestEBML(ebmlIDCodecID, []byte(codecID)),
	}
	if codecPrivate != nil {
		kids = append(kids, encodeTestEBML(ebmlIDCodecPrivate, codecPrivate))
	}
	return encodeTestEBML(ebmlIDTrackEntry, bytes.Join(append(kids, more...), nil))
}

func testMKVVideo(more ...[]byte) []byte {
	return encodeTestEBML(ebmlIDVideo, bytes.Join(append([][]byte{
		encodeTestEBML(ebmlIDPixelWidth, []byte{0x0F, 0x00}),
		encodeTestEBML(ebmlIDPixelHeight, []byte{0x08, 0x70}),
	}, more...), nil))
}

// testHVCC is an hvcC of Main 10, level 5.1, as its codec string tells.
func testHVCC() []byte {
	c := make([]byte, 23)
	c[0], c[1], c[6], c[12] = 1, 0x02, 0x90, 153
	binary.BigEndian.PutUint32(c[2:], 0x20000000)
	return c
}

func testMKVSimpleBlock(trackNum byte, relTime int16, keyframe bool, payload []byte) []byte {
	var flags byte
	if keyframe {
		flags = 0x80
	}
	blk := make([]byte, 0, 4+len(payload))
	blk = append(blk, 0x80|trackNum, byte(relTime>>8), byte(relTime), flags)
	blk = append(blk, payload...)
	return encodeTestEBML(ebmlIDSimpleBlock, blk)
}

func testMKVBlockGroup(trackNum byte, relTime int16, durTicks uint64, payload []byte) []byte {
	blk := make([]byte, 0, 4+len(payload))
	blk = append(blk, 0x80|trackNum, byte(relTime>>8), byte(relTime), 0x00)
	blk = append(blk, payload...)
	var durBytes []byte
	switch {
	case durTicks <= 0xFF:
		durBytes = []byte{byte(durTicks)}
	case durTicks <= 0xFFFF:
		durBytes = []byte{byte(durTicks >> 8), byte(durTicks)}
	default:
		durBytes = []byte{byte(durTicks >> 16), byte(durTicks >> 8), byte(durTicks)}
	}
	return encodeTestEBML(ebmlIDBlockGroup, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDBlock, blk),
		encodeTestEBML(ebmlIDBlockDuration, durBytes),
	}, nil))
}
func be16(vs ...int) (b []byte) {
	for _, v := range vs {
		b = binary.BigEndian.AppendUint16(b, uint16(v))
	}
	return b
}

func testPGSSegment(kind byte, body ...[]byte) []byte {
	b := bytes.Join(body, nil)
	return append(append([]byte{kind}, be16(len(b))...), b...)
}

// testPGSScreen is a composition in state on a 1920×1080 frame: each show is
// an object placement from its object ID on.
func testPGSScreen(state, palette byte, shows ...[]byte) []byte {
	return testPGSSegment(0x16, be16(1920, 1080), []byte{0x10}, be16(1), []byte{state, 0, palette, byte(len(shows))}, bytes.Join(shows, nil))
}

func testPGSShow(object, x, y int) []byte {
	return append(append(be16(object), 0, 0), be16(x, y)...)
}

// testPGSBox is an object of w by h in palette entry 1, its first column 2.
// Its rows are a color, then a run of a two-byte length.
func testPGSBox(object, w, h int) []byte {
	row := []byte{2, 0, 0xC0 | byte((w-1)>>8), byte(w - 1), 1, 0, 0}
	rle := bytes.Repeat(row, h)
	return testPGSSegment(0x15, be16(object), []byte{0, 0xC0}, []byte{0, 0, 0}, be16(w, h), rle)
}

// testPGSPalette has white at alpha a as entry 1 and opaque red as 2.
func testPGSPalette(id, a byte) []byte {
	return testPGSSegment(0x14, []byte{id, 0, 1, 235, 128, 128, a, 2, 63, 240, 102, 255})
}

var testPGSEnd = testPGSSegment(0x80)

// buildPGSMKV is a 24 s MKV in three segments of 8 s, with a Chinese PGS track
// 3 and an English one, 4, compressed:
//
//	1 s    a box at 860, 900 (track 4: at 10, 20)
//	3 s    the same box in another palette, a set that builds on the last
//	5 s    nothing
//	7 s    a box until the next set, which is at 17 s
//	17 s   a box for 2 s
func buildPGSMKV(t *testing.T) []byte {
	return buildPGSMKVWithTracks(t, testMKVTrack(1, 1, "V_MPEGH/ISO/HEVC", testHVCC(), testMKVVideo()))
}

func buildPGSMKVWithTracks(t *testing.T, tracks ...[]byte) []byte {
	t.Helper()
	f32 := func(v float32) []byte { return binary.BigEndian.AppendUint32(nil, math.Float32bits(v)) }
	deflate := func(b []byte) []byte {
		var z bytes.Buffer
		w := zlib.NewWriter(&z)
		w.Write(b)
		w.Close()
		return z.Bytes()
	}
	set := func(parts ...[]byte) []byte { return bytes.Join(append(parts, testPGSEnd), nil) }
	box := func(x, y int) []byte {
		return set(testPGSScreen(0x80, 0, testPGSShow(7, x, y)), testPGSPalette(0, 255), testPGSBox(7, 200, 60))
	}
	compressed := encodeTestEBML(ebmlIDContentEncodings, encodeTestEBML(ebmlIDContentEncoding,
		encodeTestEBML(ebmlIDContentCompression, encodeTestEBML(ebmlIDContentCompAlgo, []byte{0}))))
	head := append(encodeTestEBML(ebmlIDInfo, append(
		encodeTestEBML(ebmlIDTimestampScale, []byte{0x0F, 0x42, 0x40}), encodeTestEBML(ebmlIDDuration, f32(24000))...)),
		encodeTestEBML(ebmlIDTracks, bytes.Join([][]byte{
			bytes.Join(tracks, nil),
			testMKVTrack(3, 17, "S_HDMV/PGS", nil, encodeTestEBML(ebmlIDLanguage, []byte("chi"))),
			testMKVTrack(4, 17, "S_HDMV/PGS", nil, encodeTestEBML(ebmlIDLanguage, []byte("eng")), compressed),
		}, nil))...)
	cluster := func(ms int, blocks ...[]byte) []byte {
		return encodeTestEBML(ebmlIDCluster, append(encodeTestEBML(ebmlIDTimestamp, be16(ms)),
			append(testMKVSimpleBlock(1, 0, true, []byte{0, 0, 0, 4, 0x26, 0x01, 0xAA, 0x01}), bytes.Join(blocks, nil)...)...))
	}
	clusters := [][]byte{
		cluster(0,
			testMKVSimpleBlock(3, 1000, true, box(860, 900)),
			testMKVSimpleBlock(4, 1000, true, deflate(box(10, 20))),
			testMKVSimpleBlock(3, 3000, true, set(testPGSScreen(0, 1, testPGSShow(7, 860, 900)), testPGSPalette(1, 128))),
			testMKVSimpleBlock(3, 5000, true, set(testPGSScreen(0, 0))),
			testMKVSimpleBlock(3, 7000, true, box(100, 200))),
		cluster(8000),
		cluster(16000, testMKVBlockGroup(3, 1000, 2000, box(300, 400))),
	}
	at, cues := len(head), []byte(nil)
	for i, c := range clusters {
		cues = append(cues, encodeTestEBML(ebmlIDCuePoint, append(encodeTestEBML(ebmlIDCueTime, be16(8000*i)),
			encodeTestEBML(ebmlIDCueTrackPositions, append(encodeTestEBML(ebmlIDCueTrack, []byte{1}), encodeTestEBML(ebmlIDCueClusterPos, be16(at))...))...))...)
		at += len(c)
	}
	return append(encodeTestEBML(ebmlIDHeader, encodeTestEBML(0x4282, []byte("matroska"))),
		encodeTestEBML(ebmlIDSegment, append(append(head, bytes.Join(clusters, nil)...), encodeTestEBML(ebmlIDCues, cues)...))...)
}

func pgsShown(t *testing.T, u *Stream, track uint64, at time.Duration) (*SubtitlePicture, time.Duration) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		pic, next, reading := u.SubtitlePicture(track, at)
		if !reading || next != pgsPoll {
			return pic, next
		}
		if time.Now().After(deadline) {
			t.Fatalf("track %d at %v: still reading", track, at)
		}
	}
}

func wantPGSBox(t *testing.T, pic *SubtitlePicture, x, y int, fill color.RGBA) {
	t.Helper()
	if pic == nil || len(pic.Parts) != 1 || pic.W != 1920 || pic.H != 1080 {
		t.Fatalf("subtitle = %+v, want one picture on 1920×1080", pic)
	}
	p := pic.Parts[0]
	if p.X != x || p.Y != y || p.Image.Rect.Dx() != 200 || p.Image.Rect.Dy() != 60 {
		t.Fatalf("picture at %d,%d of %v, want 200×60 at %d,%d", p.X, p.Y, p.Image.Rect, x, y)
	}
	if got := p.Image.RGBAAt(199, 59); got != fill {
		t.Fatalf("fill = %v, want %v", got, fill)
	}
}
func TestMKVPGSStream(t *testing.T) {
	raw := buildPGSMKV(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "movie.mkv", time.Time{}, bytes.NewReader(raw))
	}))
	defer server.Close()
	u, err := Open(t.Context(), server.Client(), server.URL+"/movie.mkv", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !u.HEVC {
		t.Fatal("missing HEVC flag")
	}
	if len(u.Subtitles) != 2 || !u.Subtitles[0].Picture() || !u.Subtitles[1].Picture() {
		t.Fatal(u.Subtitles)
	}
	root := strings.TrimSuffix(u.URL, "stream.m3u8")
	get := func(leaf string) string {
		resp, err := http.Get(root + leaf)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(leaf, resp.Status, err)
		}
		return string(b)
	}
	for _, leaf := range strings.Split(get("media.m3u8"), "\n") {
		if strings.HasPrefix(leaf, "mkv/") {
			get(leaf)
		}
	}
	white, half := color.RGBA{255, 255, 255, 255}, color.RGBA{128, 128, 128, 128}
	if pic, next := pgsShown(t, u, 3, 500*time.Millisecond); pic != nil || next != 500*time.Millisecond {
		t.Fatalf("before the first: %+v, next in %v", pic, next)
	}
	pic, next := pgsShown(t, u, 3, 2*time.Second)
	wantPGSBox(t, pic, 860, 900, white)
	if next != time.Second {
		t.Fatalf("next change in %v, want 1s", next)
	}
	if red := pic.Parts[0].Image.RGBAAt(0, 0); red.R < 240 || red.G > 10 || red.B > 10 {
		t.Fatalf("red = %v", red)
	}
	pic, _ = pgsShown(t, u, 3, 4*time.Second)
	wantPGSBox(t, pic, 860, 900, half)
	if pic, _ = pgsShown(t, u, 3, 6*time.Second); pic != nil {
		t.Fatalf("an empty display set shows %+v", pic)
	}
	pic, _ = pgsShown(t, u, 3, 12*time.Second) // into the next segment
	wantPGSBox(t, pic, 100, 200, white)
	pic, next = pgsShown(t, u, 3, 18*time.Second)
	wantPGSBox(t, pic, 300, 400, white)
	if next != time.Second {
		t.Fatalf("a block of 2s ends in %v, want 1s", next)
	}
	if pic, _ = pgsShown(t, u, 3, 20*time.Second); pic != nil {
		t.Fatalf("past the block's duration: %+v", pic)
	}
	pic, _ = pgsShown(t, u, 4, 2*time.Second) // the compressed track
	wantPGSBox(t, pic, 10, 20, white)
	if got := u.Caption(3, 2*time.Second); got != "" {
		t.Fatalf("text of a picture track = %q", got)
	}
}
