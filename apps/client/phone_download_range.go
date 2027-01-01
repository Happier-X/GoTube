package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

var errMovieRange = errors.New("分片范围不完整或格式不支持，请在线播放")

// A zero length means the entire resource. The parser resolves all implicit
// offsets before making any segment requests.
type movieRange struct{ offset, length int64 }
type movieRangeKey struct{}

func parseMovieRange(raw string) (movieRange, error) {
	size, start, explicit := strings.Cut(strings.TrimSpace(raw), "@")
	n, err := strconv.ParseUint(size, 10, 63)
	if err != nil || n == 0 {
		return movieRange{}, errMovieRange
	}
	span := movieRange{offset: -1, length: int64(n)}
	if explicit {
		off, err := strconv.ParseUint(start, 10, 63)
		if err != nil || int64(off) > math.MaxInt64-span.length {
			return movieRange{}, errMovieRange
		}
		span.offset = int64(off)
	}
	return span, nil
}

func parseMovieInit(base *url.URL, line string) (*hlsPart, error) {
	attrs := map[string]string{}
	for line != "" {
		a := keyAttribute.FindStringSubmatch(line)
		if a == nil || a[3] == "," && len(a[0]) == len(line) || !strings.HasPrefix(a[2], `"`) {
			return nil, errMovieRange
		}
		if _, dup := attrs[a[1]]; dup || (a[1] != "URI" && a[1] != "BYTERANGE") {
			return nil, errMovieRange
		}
		attrs[a[1]] = strings.Trim(a[2], `"`)
		line = line[len(a[0]):]
	}
	u, err := base.Parse(attrs["URI"])
	if attrs["URI"] == "" || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return nil, errMovieRange
	}
	value, ranged := attrs["BYTERANGE"]
	if !ranged {
		return &hlsPart{raw: u.String()}, nil
	}
	span, err := parseMovieRange(value)
	if err != nil || span.offset < 0 {
		return nil, errMovieRange
	}
	return &hlsPart{raw: u.String(), span: span}, nil
}

func (s movieRange) bounds() string {
	return fmt.Sprintf("%d-%d", s.offset, s.offset+s.length-1)
}

// Scope the header to this one request. Playlist and ordinary file downloads
// must not inherit the byte range of a previous segment.
func applyMovieRange(req *http.Request) {
	if span, ok := req.Context().Value(movieRangeKey{}).(movieRange); ok {
		if span.length > 0 {
			req.Header.Set("Range", "bytes="+span.bounds())
		}
		req.Header.Set("Accept-Encoding", "identity")
	}
}

func (s movieRange) validResponse(r *http.Response) bool {
	if r.Uncompressed || strings.HasPrefix(strings.ToLower(r.Header.Get("Content-Type")), "multipart/") {
		return false
	}
	for _, enc := range r.Header.Values("Content-Encoding") {
		if !strings.EqualFold(enc, "identity") {
			return false
		}
	}
	if s.length == 0 {
		return r.StatusCode == http.StatusOK && len(r.Header.Values("Content-Range")) == 0
	}
	if r.StatusCode != http.StatusPartialContent ||
		r.ContentLength >= 0 && r.ContentLength != s.length ||
		len(r.Header.Values("Content-Range")) != 1 {
		return false
	}
	prefix, size, found := strings.Cut(r.Header.Get("Content-Range"), "/")
	if !found || !strings.EqualFold(prefix, "bytes "+s.bounds()) {
		return false
	}
	if size == "*" {
		return true
	}
	n, err := strconv.ParseUint(size, 10, 63)
	return err == nil && int64(n) >= s.offset+s.length
}

func (p *partReader) downloadPart(ctx context.Context, fetch movieFetch, out io.Writer, part hlsPart, mp4, init bool) (int64, error) {
	if mp4 || part.span.length != 0 {
		ctx = context.WithValue(ctx, movieRangeKey{}, part.span)
	}
	resp, err := fetch(ctx, part.raw)
	if err != nil {
		return 0, errors.New("分片下载失败")
	}
	defer resp.Body.Close()
	if !mp4 && part.span.length == 0 {
		if resp.StatusCode != http.StatusOK {
			return 0, errors.New("分片下载失败")
		}
		return p.copyPart(out, resp.Body, part)
	}
	if !part.span.validResponse(resp) {
		return 0, errMovieRange
	}
	length := part.span.length
	if length == 0 {
		length = resp.ContentLength
	}
	var r io.Reader = resp.Body
	if length >= 0 {
		r = io.LimitReader(r, length)
	}
	var n int64
	if mp4 {
		n, err = copyMovieBoxes(out, r, length, init)
	} else {
		n, err = p.copyPart(out, r, part)
	}
	if err != nil {
		return n, err
	}
	// Check the actual bytes even for a chunked response without Content-Length.
	var extra [1]byte
	if length >= 0 && n != length {
		return n, errMovieRange
	}
	if _, err := io.ReadFull(resp.Body, extra[:]); err != io.EOF {
		return n, errMovieRange
	}
	return n, nil
}

// Stream complete top-level ISO BMFF boxes. A page, a TS segment or a
// truncated range must never become the middle of a cached MP4 file.
func copyMovieBoxes(dst io.Writer, r io.Reader, size int64, init bool) (int64, error) {
	var off int64
	var moov, moof, mdat bool
	var header [16]byte
	for size < 0 || off < size {
		if _, err := io.ReadFull(r, header[:8]); err != nil {
			// A standalone object may have no Content-Length. Only a clean
			// EOF exactly between complete boxes is a valid terminator.
			if size < 0 && err == io.EOF {
				break
			}
			return off, errMovieRange
		}
		length := int64(binary.BigEndian.Uint32(header[:4]))
		h := int64(8)
		if length == 1 {
			if _, err := io.ReadFull(r, header[8:]); err != nil {
				return off, errMovieRange
			}
			length = int64(binary.BigEndian.Uint64(header[8:]))
			h = 16
		}
		if length < h || length > math.MaxInt64-off || size >= 0 && length > size-off {
			return off, errMovieRange
		}
		kind := string(header[4:8])
		if init && off == 0 && kind != "ftyp" {
			return off, errMovieRange
		}
		switch kind {
		case "ftyp":
			if !init || off != 0 || length < h+8 {
				return off, errMovieRange
			}
		case "moov":
			if !init || moov || length == h {
				return off, errMovieRange
			}
			moov = true
		case "moof":
			if init || moof && !mdat || length == h {
				return off, errMovieRange
			}
			moof, mdat = true, false
		case "mdat":
			if !moof || length == h {
				return off, errMovieRange
			}
			mdat = true
		case "styp", "sidx", "ssix", "prft", "emsg", "free", "skip", "mfra":
		default:
			return off, errMovieRange
		}
		if n, err := dst.Write(header[:h]); err != nil || int64(n) != h {
			return off, errMovieRange
		}
		if _, err := io.CopyN(dst, r, length-h); err != nil {
			return off, errMovieRange
		}
		off += length
	}
	if init && !moov || !init && !mdat {
		return off, errMovieRange
	}
	return off, nil
}
