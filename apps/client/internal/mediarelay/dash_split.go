package mediarelay

import (
	"bytes"
	"cmp"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// SplitDASH resolves two independently playable files. The caller keeps the
// URLs private and binds each one to a fixed local playback path.
func (l *Route) SplitDASH(ctx context.Context) (video, audio string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, l.source, nil)
	if err != nil || !l.splitURL(req.URL) {
		return "", "", errMPD
	}
	for k, v := range l.headers {
		req.Header.Set(k, v)
	}
	resp, err := l.fetch(req, 2)
	if err != nil {
		return "", "", err
	}
	defer resp.Body.Close()
	base := req.URL
	if resp.Request != nil && resp.Request.URL != nil {
		base = resp.Request.URL
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxMPD || !l.splitURL(base) {
		return "", "", errMPD
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxMPD+1))
	if err != nil {
		return "", "", err
	}
	if len(data) > maxMPD {
		return "", "", errMPD
	}
	return l.splitMPD(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")), base)
}

// ServeSplitFile takes a source returned by SplitDASH, never a request parameter.
func (l *Route) ServeSplitFile(w http.ResponseWriter, r *http.Request, source string) {
	u, err := url.Parse(source)
	if err != nil || !l.splitURL(u) {
		http.NotFound(w, r)
		return
	}
	child := *l
	child.source = source
	child.Serve(w, r, child.root)
}

func (l *Route) splitURL(u *url.URL) bool {
	if u.Scheme != "https" && u.Scheme != "http" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return false
	}
	raw := u.String()
	return len(raw) <= 8192 && l.allowed(raw)
}

// BaseURLs at one level are alternatives. Keep document order without
// multiplying the number of candidates at each successive level.
func (l *Route) splitBase(parent *url.URL, refs []string) (*url.URL, error) {
	base := parent
	for i, s := range refs {
		ref := strings.TrimSpace(s)
		if ref == "" || len(ref) > 8192 || variable.MatchString(ref) {
			return nil, errMPD
		}
		u, err := parent.Parse(ref)
		if err != nil || !l.splitURL(u) {
			return nil, errMPD
		}
		if i == 0 {
			base = u
		}
	}
	return base, nil
}

var splitZeroStart = regexp.MustCompile(`^P(0+D|(?:0+D)?T(?:0+H)?(?:0+M)?(?:0+(?:\.0+)?S)?)$`)

// Check the entire document, including inherited addressing and protection
// descriptors that encoding/xml would otherwise silently skip.
func validSplitMPD(data []byte) bool {
	d := xml.NewDecoder(bytes.NewReader(data))
	depth, periods := 0, 0
	root, inBase := false, false
	for {
		tok, err := d.Token()
		if err == io.EOF {
			return root && depth == 0 && periods == 1
		}
		if err != nil {
			return false
		}
		switch t := tok.(type) {
		case xml.Directive:
			return false
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return false
			}
		case xml.EndElement:
			depth--
			inBase = false
		case xml.StartElement:
			name := t.Name.Local
			if depth == 0 {
				if root || name != "MPD" {
					return false
				}
				root = true
			}
			depth++
			if depth > 64 || inBase {
				return false
			}
			switch name {
			case "Period":
				periods++
				if depth != 2 || periods > 1 {
					return false
				}
			case "BaseURL":
				inBase = true
			case "ContentProtection", "Protection", "pssh", "SegmentTemplate", "SegmentList", "SegmentTimeline", "SegmentURL", "SubRepresentation", "Preselection":
				return false
			}
			for _, a := range t.Attr {
				value := strings.TrimSpace(a.Value)
				switch a.Name.Local {
				case "type":
					if name == "MPD" && value != "static" {
						return false
					}
				case "start":
					if name == "Period" && (!splitZeroStart.MatchString(value) || strings.HasSuffix(value, "T")) {
						return false
					}
				case "presentationTimeOffset", "presentationTimeDelta", "eptDelta":
					if value == "" || strings.Trim(value, "0") != "" {
						return false
					}
				case "indexRange", "range":
					if name == "SegmentBase" || name == "Initialization" || name == "RepresentationIndex" {
						span, ok := parseRelayRange("bytes=" + value)
						if !ok || span.first < 0 || span.last < 0 {
							return false
						}
					}
				case "href", "base", "sourceURL", "default_KID", "dependencyId", "initializationSetRef":
					return false
				}
			}
		}
	}
}

type splitFormat struct {
	Bases     []string `xml:"BaseURL"`
	MIME      string   `xml:"mimeType,attr"`
	Kind      string   `xml:"contentType,attr"`
	Codecs    string   `xml:"codecs,attr"`
	Bandwidth uint64   `xml:"bandwidth,attr"`
}

type splitTrack struct {
	url       string
	preferred bool
	bandwidth uint64
}

func (f splitFormat) withDefaults(parent splitFormat) (mime, codecs string) {
	mime = strings.ToLower(strings.TrimSpace(cmp.Or(f.MIME, parent.MIME)))
	kind := strings.ToLower(strings.TrimSpace(cmp.Or(f.Kind, parent.Kind)))
	codecs = strings.ToLower(strings.TrimSpace(cmp.Or(f.Codecs, parent.Codecs)))
	if strings.Contains(codecs, ",") || kind != "" && mime != kind+"/mp4" {
		return "", ""
	}
	return mime, codecs
}

func (t *splitTrack) consider(raw string, preferred bool, bw uint64) {
	if t.url == "" || preferred && !t.preferred || preferred == t.preferred && bw > t.bandwidth {
		*t = splitTrack{raw, preferred, bw}
	}
}

func (l *Route) splitMPD(data []byte, manifest *url.URL) (string, string, error) {
	var doc struct {
		Bases  []string `xml:"BaseURL"`
		Period struct {
			Bases []string `xml:"BaseURL"`
			Sets  []struct {
				splitFormat
				Reps []splitFormat `xml:"Representation"`
			} `xml:"AdaptationSet"`
		} `xml:"Period"`
	}
	if !validSplitMPD(data) || xml.Unmarshal(data, &doc) != nil {
		return "", "", errMPD
	}
	root, err := l.splitBase(manifest, doc.Bases)
	if err != nil {
		return "", "", err
	}
	period, err := l.splitBase(root, doc.Period.Bases)
	if err != nil {
		return "", "", err
	}
	var video, audio splitTrack
	manifestURL := manifest.String()
	for _, set := range doc.Period.Sets {
		base, err := l.splitBase(period, set.Bases)
		if err != nil {
			return "", "", err
		}
		for _, rep := range set.Reps {
			file, err := l.splitBase(base, rep.Bases)
			if err != nil {
				return "", "", err
			}
			raw := file.String()
			if raw == manifestURL || raw == l.source || file.Path == "" || strings.HasSuffix(file.Path, "/") {
				continue
			}
			switch strings.ToLower(path.Ext(file.Path)) {
			case ".mpd", ".m3u8", ".m4s", ".cmfv", ".cmfa":
				continue
			}
			mime, codecs := rep.withDefaults(set.splitFormat)
			codec, _, _ := strings.Cut(codecs, ".")
			if codec == "encv" || codec == "enca" {
				return "", "", errMPD
			}
			switch mime {
			case "video/mp4":
				if codec != "mp4a" {
					video.consider(raw, codec == "avc1" || codec == "avc3", rep.Bandwidth)
				}
			case "audio/mp4":
				if codec != "avc1" && codec != "avc3" {
					aac := codecs == "mp4a" || codecs == "mp4a.40" || strings.HasPrefix(codecs, "mp4a.40.")
					audio.consider(raw, aac, rep.Bandwidth)
				}
			}
		}
	}
	if video.url == "" || audio.url == "" || video.url == audio.url {
		return "", "", errMPD
	}
	return video.url, audio.url, nil
}
