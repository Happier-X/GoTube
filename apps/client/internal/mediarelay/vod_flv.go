// Adapted from MyDouyin b832a7eb internal/media/flv.go (Apache-2.0).
// GoTube uses the route transport and remuxes independent ranges with segmentFLV.
package mediarelay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const vodFLVScanLimit = 32 << 20

type vodFLVKey struct{ pos, ms int64 }
type vodFLVPlan struct {
	route        *Route
	life         context.Context
	total        int64
	prefix, file []byte
	keys         []vodFLVKey // segment starts followed by an exclusive end marker
	playlist     string
}

func (l *Route) vodFLVRange(ctx context.Context, span string) (*http.Response, relayRange, int64, error) {
	if !l.allowed(l.source) {
		return nil, relayRange{}, 0, errors.New("flv: source denied")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.source, nil)
	if err != nil {
		return nil, relayRange{}, 0, err
	}
	for k, v := range l.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept-Encoding", "identity")
	req.Header.Set("Range", span)
	resp, err := l.fetch(req, 2)
	if err != nil {
		return nil, relayRange{}, 0, err
	}
	got, total, ok := relaySpan(resp)
	if !ok {
		resp.Body.Close()
		return nil, got, 0, errors.New("flv: invalid upstream range")
	}
	return resp, got, total, nil
}

// OpenFLV prepares a fixed stream.m3u8 leaf for a single playback lifetime.
func (l *Route) OpenFLV(life context.Context) (func(http.ResponseWriter, *http.Request, string), error) {
	resp, span, total, err := l.vodFLVRange(life, "bytes=0-")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if span.first != 0 {
		return nil, errors.New("flv: missing beginning")
	}
	p := &vodFLVPlan{route: l, life: life, total: total}
	var input io.Reader = resp.Body
	if resp.StatusCode == http.StatusOK {
		// A server ignoring Range can still serve a bounded local file.
		if total > vodFLVScanLimit {
			return nil, errors.New("flv: range support required")
		}
		p.file, err = io.ReadAll(io.LimitReader(input, vodFLVScanLimit+1))
		if err != nil {
			return nil, err
		}
		if len(p.file) > vodFLVScanLimit || total >= 0 && int64(len(p.file)) != total {
			return nil, errors.New("flv: invalid file length")
		}
		p.total = int64(len(p.file))
		input = bytes.NewReader(p.file)
	}
	if err = p.index(bufio.NewReader(io.LimitReader(input, vodFLVScanLimit))); err != nil {
		return nil, err
	}
	var body strings.Builder
	var target int64
	for i, k := range p.keys[1:] {
		dur := k.ms - p.keys[i].ms
		target = max(target, (dur+999)/1000)
		fmt.Fprintf(&body, "#EXTINF:%.3f,\n%d.ts\n", float64(dur)/1000, i)
	}
	p.playlist = fmt.Sprintf("#EXTM3U\n#EXT-X-VERSION:3\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-TARGETDURATION:%d\n#EXT-X-MEDIA-SEQUENCE:0\n%s#EXT-X-ENDLIST\n", target, body.String())
	return p.serve, nil
}

func (p *vodFLVPlan) fromMeta(m vodFLVMeta, first int64) bool {
	if len(m.times) == 0 || len(m.times) != len(m.positions) || m.positions[0] != float64(first) || !(m.duration > 0 && m.duration < 1<<32/1000.0) {
		return false
	}
	keys := make([]vodFLVKey, 0, len(m.times)+1)
	for i, t := range m.times {
		pos := m.positions[i]
		if !(pos >= 0 && pos < float64(p.total) && pos == math.Trunc(pos) && t >= 0 && t <= m.duration) {
			return false
		}
		k := vodFLVKey{int64(pos), int64(math.Round(t * 1000))}
		if i > 0 && (k.ms <= keys[i-1].ms || k.pos <= keys[i-1].pos) {
			return false
		}
		keys = append(keys, k)
	}
	return p.group(keys, max(int64(math.Round(m.duration*1000)), keys[len(keys)-1].ms+40))
}

func (p *vodFLVPlan) group(keys []vodFLVKey, end int64) bool {
	if len(keys) == 0 {
		return false
	}
	out := []vodFLVKey{keys[0]}
	for i, k := range keys {
		last := out[len(out)-1]
		if k.pos-last.pos > vodFLVScanLimit || i > 0 && k.ms <= keys[i-1].ms {
			return false
		}
		if k.ms-last.ms >= 4000 {
			out = append(out, k)
		}
	}
	last := out[len(out)-1]
	if end <= last.ms || p.total-last.pos > vodFLVScanLimit {
		return false
	}
	p.keys = append(out, vodFLVKey{p.total, end})
	return true
}

func (p *vodFLVPlan) index(r io.Reader) error {
	var h [11]byte
	if _, err := io.ReadFull(r, h[:9]); err != nil {
		return err
	}
	offset := int64(binary.BigEndian.Uint32(h[5:9]))
	if string(h[:4]) != "FLV\x01" || offset < 9 || offset > 65536 {
		return errors.New("flv: invalid header")
	}
	p.prefix = make([]byte, offset+4)
	copy(p.prefix, h[:9])
	if _, err := io.ReadFull(r, p.prefix[9:]); err != nil {
		return err
	}
	if binary.BigEndian.Uint32(p.prefix[offset:]) != 0 {
		return errors.New("flv: invalid first tag")
	}
	var meta vodFLVMeta
	var parser flvStream
	var keys []vodFLVKey
	var last, enhancedMeta int64
	step := int64(40)
	var buf []byte
	for pos := offset + 4; pos < p.total; {
		if err := p.life.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return err
		}
		n := int(h[1])<<16 | int(h[2])<<8 | int(h[3])
		if n > flvMaxTag || pos+int64(n)+15 > p.total {
			return errors.New("flv: invalid tag length")
		}
		if cap(buf) < n+4 {
			buf = make([]byte, n+4)
		}
		if _, err := io.ReadFull(r, buf[:n+4]); err != nil {
			return err
		}
		if binary.BigEndian.Uint32(buf[n:n+4]) != uint32(n+11) {
			return errors.New("flv: invalid tag trailer")
		}
		b := buf[:n]
		config := false
		switch h[0] {
		case 18:
			if len(keys) == 0 {
				meta = parseVODFLVMeta(b)
			}
		case 8:
			if _, err := parser.flvAudioTag(b); err != nil {
				return err
			}
			config = n > 2 && b[0]>>4 == 10 && b[1] == 0
		case 9:
			f, err := parser.flvVideoTag(b)
			if err != nil {
				return err
			}
			config = n >= 5 && (b[0]&128 == 0 && b[1] == 0 || b[0]&128 != 0 && b[0]&15 == 0)
			// FFmpeg may index the enhanced RTMP video metadata tag immediately before the first picture.
			if n >= 5 && b[0]&0x8f == 0x84 {
				enhancedMeta = pos
			}
			ms := int64(binary.BigEndian.Uint32(h[4:8])>>8 | uint32(h[7])<<24)
			if f.key {
				if len(keys) == 0 {
					if p.fromMeta(meta, pos) || enhancedMeta != 0 && p.fromMeta(meta, enhancedMeta) {
						return nil
					}
					if p.total > vodFLVScanLimit {
						return errors.New("flv: large file without usable index")
					}
				}
				keys = append(keys, vodFLVKey{pos, ms})
			}
			if f.video {
				enhancedMeta = 0
				if ms > last && ms-last <= 1000 {
					step = ms - last
				}
				last = ms
			}
		default:
			return errors.New("flv: invalid tag")
		}

		if config && len(keys) == 0 {
			p.prefix = append(p.prefix, h[:]...)
			p.prefix = append(p.prefix, buf[:n+4]...)
		}
		pos += int64(n) + 15
	}
	if !p.group(keys, last+step) {
		return errors.New("flv: no usable keyframe index")
	}
	return nil
}

func (p *vodFLVPlan) serve(w http.ResponseWriter, r *http.Request, leaf string) {
	if p.life.Err() != nil {
		w.WriteHeader(http.StatusGone)
		return
	}
	if r.Method != "GET" && r.Method != "HEAD" {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if leaf == "stream.m3u8" {
		w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		http.ServeContent(w, r, leaf, time.Time{}, strings.NewReader(p.playlist))
		return
	}
	i, err := strconv.Atoi(strings.TrimSuffix(leaf, ".ts"))
	if err != nil || i < 0 || i >= len(p.keys)-1 || leaf != strconv.Itoa(i)+".ts" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	stop := context.AfterFunc(p.life, cancel)
	defer stop()
	data, err := p.segment(ctx, p.keys[i].pos, p.keys[i+1].pos)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "video/mp2t")
	http.ServeContent(w, r, leaf, time.Time{}, bytes.NewReader(data))
}

func (p *vodFLVPlan) segment(ctx context.Context, start, end int64) ([]byte, error) {
	var src io.Reader
	if p.file != nil {
		src = bytes.NewReader(p.file[start:end])
	} else {
		resp, span, total, err := p.route.vodFLVRange(ctx, fmt.Sprintf("bytes=%d-%d", start, end-1))
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if total != p.total || span != (relayRange{start, end - 1}) {
			return nil, errors.New("flv: mismatched segment range")
		}
		src = resp.Body
	}
	part := &io.LimitedReader{R: src, N: end - start}
	var out []byte
	s := flvStream{ctx: ctx}
	s.mux.resetPID = map[uint16]bool{flvTSPIDPAT: true, flvTSPIDPMT: true, flvTSPIDVideo: true, flvTSPIDAudio: true}
	s.emit = func(data []byte, _ time.Duration, disc bool) error {
		if disc || len(out)+len(data) > vodFLVScanLimit {
			return errors.New("flv: invalid segment")
		}
		if out == nil {
			out = data
		} else {
			out = append(out, data...)
		}
		return nil
	}
	if err := s.readFLV(io.MultiReader(bytes.NewReader(p.prefix), part)); err != nil {
		return nil, err
	}
	if part.N != 0 {
		return nil, io.ErrUnexpectedEOF
	}
	return out, nil
}
