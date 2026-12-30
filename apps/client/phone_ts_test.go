package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestPhoneTSContinuousDecodeClock(t *testing.T) {
	// A playlist rounded 2.08 seconds to two. The next video DTS still
	// follows exactly one frame later, even when B frames reorder PTS.
	makeSegment := func(first int64, cc byte) []byte {
		var data []byte
		delays := [...]int64{7200, 14400, 3600, 3600}
		for i := range 52 {
			p := make([]byte, tsSize)
			copy(p, []byte{0x47, 0x41, 0, 0x10 | (cc+byte(i))&15, 0, 0, 1, 0xe0, 0, 0, 0x80, 0xc0, 10, 0x31, 0, 1, 0, 1, 0x11, 0, 1, 0, 1})
			dts := first + int64(i)*3600
			shiftTSStamp(p[13:], dts+delays[i%len(delays)])
			shiftTSStamp(p[18:], dts)
			data = append(data, p...)
		}
		return data
	}
	const duration = 52 * 3600
	for _, start := range []int64{126000, tsMask + 1 - duration} {
		var timeline tsTimeline
		var out bytes.Buffer
		first := makeSegment(start, 0)
		second := makeSegment(start+duration, 4)
		if _, err := timeline.copySegment(&out, bytes.NewReader(first), hlsPart{ticks: 2 * tsClockHz}); err != nil {
			t.Fatal(err)
		}
		if _, err := timeline.copySegment(&out, bytes.NewReader(second), hlsPart{discontinuity: true, ticks: duration}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes()[len(first):], second) {
			t.Fatal("rounded duration damaged continuous decode timestamps")
		}
		// A later encoder reset still needs a real adjustment.
		out.Reset()
		if _, err := timeline.copySegment(&out, bytes.NewReader(first), hlsPart{discontinuity: true}); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(out.Bytes(), makeSegment(start+2*duration, 8)) {
			t.Fatal("later reset not aligned")
		}
	}
}

type truncatedTS struct{}

func (truncatedTS) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestPhoneTSTruncatedResponse(t *testing.T) {
	packet := make([]byte, tsSize)
	packet[0] = 0x47
	src := io.MultiReader(bytes.NewReader(bytes.Repeat(packet, 3)), truncatedTS{})
	var timeline tsTimeline
	if _, err := timeline.copySegment(io.Discard, src, hlsPart{}); err == nil {
		t.Fatal("network truncation on a packet boundary accepted")
	}
}

func TestPhoneTSClockAndTracks(t *testing.T) {
	packet := func(stream, id byte, pts int64) []byte {
		p := make([]byte, tsSize)
		copy(p, []byte{0x47, 0x41, id, 0x1f, 0, 0, 1, stream, 0, 0, 0x80, 0xc0, 10, 0x31, 0, 1, 0, 1, 0x11, 0, 1, 0, 1})
		shiftTSStamp(p[13:], pts)
		shiftTSStamp(p[18:], pts-7200)
		return p
	}
	var timeline tsTimeline
	for i, s := range []struct {
		in, want int64
		cut      bool
	}{
		{tsMask - 89999, tsMask - 89999, false},
		{126000, 0, true},
		{216000, 90000, false},
		{500000, 180000, true},
	} {
		data := append(packet(0xc0, 1, s.in-1920), packet(0xe0, 0, s.in)...)
		data = append(data, bytes.Repeat([]byte{0x47, 0x1f, 0xff, 0x10}, tsSize*64)...)
		data = append(data, packet(0xe0, 0, s.in+3600)...)
		var out bytes.Buffer
		n, err := timeline.copySegment(&out, bytes.NewReader(data), hlsPart{ticks: 90000, discontinuity: s.cut})
		if err != nil || n != int64(len(data)) {
			t.Fatal(n, err)
		}
		for j, expected := range map[int]int64{0: s.want - 1920, tsSize: s.want, len(data) - tsSize: s.want + 3600} {
			p := out.Bytes()[j:]
			if tsPTS(p[13:]) != expected&tsMask || tsPTS(p[18:]) != (expected-7200)&tsMask || p[13]&0xf1 != 0x31 || p[18]&0xf1 != 0x11 {
				t.Fatalf("segment %d packet at %d: %x", i, j, p[:23])
			}
		}
	}
}

func TestPhoneTSDiscontinuity(t *testing.T) {
	// Two packets from the start of a TS segment, PCR base 63000 and
	// first video PTS 126000. A second encoder starts at the same time.
	head, _ := hex.DecodeString("47410030075000007b0c7e00000001e00000808005210007d861")
	segment := make([]byte, 2*188)
	copy(segment, head)
	copy(segment[188:], []byte{0x47, 0x01, 0, 0x11})
	for _, marker := range []string{"", "#EXT-X-DISCONTINUITY-SEQUENCE:3\n", "#EXT-X-DISCONTINUITY\n"} {
		manifest := "#EXTM3U\n#EXTINF:2.000,first\na.ts\n" + marker + "#EXTINF:2,second\nb.ts\n#EXT-X-ENDLIST"
		fetch := func(ctx context.Context, raw string) (*http.Response, error) {
			req, _ := http.NewRequestWithContext(ctx, "GET", raw, nil)
			var data io.Reader = bytes.NewReader(segment)
			if strings.HasSuffix(raw, "index.m3u8") {
				data = strings.NewReader(manifest)
			}
			return &http.Response{Request: req, StatusCode: 200, Body: io.NopCloser(data)}, nil
		}
		var out bytes.Buffer
		n, err := writePhoneMovie(t.Context(), "https://cdn.example/index.m3u8", fetch, &out, func(int64) {})
		if err != nil || n != int64(2*len(segment)) || !bytes.Equal(out.Bytes()[:len(segment)], segment) {
			t.Fatal("changed first segment", n, err)
		}
		last := out.Bytes()[len(segment):]
		if marker != "#EXT-X-DISCONTINUITY\n" {
			if !bytes.Equal(last, segment) {
				t.Fatal("changed an unmarked stream")
			}
			continue
		}
		// After a two-second shift the PCR base is 243000, PTS is 306000.
		want, _ := hex.DecodeString("4741003207500001da9c7e00000001e0000080800521001356a1")
		if !bytes.Equal(last[:len(want)], want) || last[191] != 0x13 {
			t.Fatalf("second sequence starts at %x, next counter %x", last[:len(want)], last[191])
		}
	}
}
