// Adapted from MyDouyin ce63a428cf4f internal/media/m3u8_ad.go
// (Apache-2.0) and GoTube MoonMediaRelay.kt.
package mediarelay

import (
	"math"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	externalRendition = regexp.MustCompile(`(?im)^\s*#EXT-X-MEDIA\s*:[^\r\n]*\bURI\s*=`)
	adComponent       = regexp.MustCompile(`(?i)(^|/)(ads?|advert(isement)?|sponsor|preroll|midroll|postroll|adjump|redtraffic)[0-9]*(/|[._-]|$)`)
	escapedByte       = regexp.MustCompile(`%[a-fA-F0-9]{2}`)
	adMarker          = regexp.MustCompile(`(?i)(SCTE35|X-SCTE|CLASS="ad"|ID="?ad([0-9._"-]|$))`)
)

func adSegment(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	// Decode unreserved bytes once without turning an encoded slash into a delimiter.
	p := escapedByte.ReplaceAllStringFunc(u.EscapedPath(), func(s string) string {
		v, _ := url.PathUnescape(s)
		c := v[0]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.Contains("-._~", v) {
			return v
		}
		return s
	})
	return adComponent.MatchString(path.Clean(p))
}

type vodSegment struct {
	tags      []string
	uri       string
	duration  float64
	split, ad bool
}

// Only infer a short discontinuity group when no explicit markers exist.
// A cue or path match already identifies the cut; do not trim nearby content.
func markShortBursts(segs []vodSegment) {
	type group struct {
		start, end int
		duration   float64
	}
	var groups []group
	var longest float64
	for i, s := range segs {
		if s.ad {
			return
		}
		if i == 0 || s.split {
			groups = append(groups, group{start: i})
		}
		g := &groups[len(groups)-1]
		g.end = i + 1
		g.duration += s.duration
		longest = max(longest, g.duration)
	}
	for _, g := range groups {
		if g.duration <= 120 && g.duration*3 <= longest && g.end-g.start <= 12 && len(segs)-(g.end-g.start) >= 2 {
			for i := g.start; i < g.end; i++ {
				segs[i].ad = true
			}
		}
	}
}

func filterVODPlaylist(body string) string {
	if !strings.Contains(body, "#EXT-X-ENDLIST") || !strings.Contains(body, "#EXTINF") {
		return body
	}
	var head, tail []string
	var segs []vodSegment
	var pending vodSegment
	var cue, ended bool
	for raw := range strings.Lines(strings.TrimPrefix(body, "\ufeff")) {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		tag, value, _ := strings.Cut(line, ":")
		tag = strings.TrimSpace(tag)
		if ended {
			if !strings.HasPrefix(line, "#") || strings.HasPrefix(line, "#EXT") {
				return body
			}
			tail = append(tail, line)
			continue
		}
		switch tag {
		case "#EXT-X-KEY":
			if strings.TrimSpace(value) != "METHOD=NONE" {
				return body
			}
			head = append(head, line)
		case "#EXT-X-STREAM-INF", "#EXT-X-I-FRAME-STREAM-INF", "#EXT-X-MEDIA", "#EXT-X-MAP", "#EXT-X-BYTERANGE", "#EXT-X-PART", "#EXT-X-SKIP", "#EXT-X-I-FRAMES-ONLY", "#EXT-X-SESSION-KEY":
			return body
		case "#EXT-X-CUE-OUT", "#EXT-X-CUE-IN":
			if cue == (tag == "#EXT-X-CUE-OUT") {
				return body
			}
			cue = !cue
		case "#EXT-X-CUE-OUT-CONT":
			if !cue {
				return body
			}
		case "#EXT-X-DISCONTINUITY":
			pending.split = true
		case "#EXT-X-ENDLIST":
			if line != tag || pending.duration != 0 || cue || len(pending.tags) > 0 {
				return body
			}
			ended = true
			tail = append(tail, line)
		case "#EXTINF":
			d, _, _ := strings.Cut(value, ",")
			n, err := strconv.ParseFloat(strings.TrimSpace(d), 64)
			if err != nil || !(n > 0) || math.IsInf(n, 0) || pending.duration != 0 {
				return body
			}
			pending.duration = n
			pending.tags = append(pending.tags, line)
		case "#EXT-X-GAP", "#EXT-X-PROGRAM-DATE-TIME", "#EXT-X-BITRATE":
			pending.tags = append(pending.tags, line)
		default:
			if strings.HasPrefix(line, "#") {
				if strings.HasPrefix(tag, "#EXT-X-") && adMarker.MatchString(line) {
					pending.ad = true
					pending.tags = append(pending.tags, line)
				} else if len(segs) == 0 && pending.duration == 0 {
					head = append(head, line)
				} else {
					pending.tags = append(pending.tags, line)
				}
				continue
			}
			if pending.duration == 0 {
				return body
			}
			pending.uri = line
			pending.ad = pending.ad || cue || adSegment(line)
			segs = append(segs, pending)
			pending = vodSegment{}
		}
	}
	if !ended {
		return body
	}
	markShortBursts(segs)
	var kept, removed float64
	var splice bool
	out := head
	for _, s := range segs {
		if s.ad {
			removed += s.duration
			splice = true
			continue
		}
		if kept > 0 && (splice || s.split) {
			out = append(out, "#EXT-X-DISCONTINUITY")
		}
		out = append(out, s.tags...)
		out = append(out, s.uri)
		kept += s.duration
		splice = false
	}
	if removed == 0 || removed > kept {
		return body
	}
	return strings.Join(append(out, tail...), "\n") + "\n"
}
