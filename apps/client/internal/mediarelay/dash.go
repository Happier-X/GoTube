package mediarelay

import (
	"bytes"
	"crypto/hmac"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

const maxMPD = 4 << 20

var errMPD = errors.New("unsupported DASH manifest")
var variable = regexp.MustCompile(`\$\$|\$(RepresentationID|Number|Time|Bandwidth|SubNumber)(%0?[0-9]{1,2}[diouxX])?\$`)
var parameter = regexp.MustCompile(`^[a-zA-Z0-9_~-][a-zA-Z0-9_~.-]{0,127}$`)

// Keep manifest-defined BaseURL levels as directories so inherited templates
// also resolve against representation-specific bases. Only the substitutions
// are supplied by the player, never the upstream path or query.
func (l *Route) dashLink(base, ref string, directory, template bool) (string, error) {
	if ref == "" || len(ref) > 8192 || strings.ContainsRune(ref, 0) {
		return "", errMPD
	}
	kind := "s"
	if directory {
		kind = "b"
	} else if template {
		kind = "t"
	}
	raw := kind + base + "\x00" + ref
	path := l.signature(raw) + "." + base64.RawURLEncoding.EncodeToString([]byte(raw))
	if directory {
		return path + "/", nil
	}
	if template {
		for _, token := range variable.FindAllString(ref, -1) {
			if token != "$$" {
				path += "!" + token
			}
		}
	}
	return path, nil
}

func (l *Route) dashTarget(leaf string) string {
	if len(leaf) > 65536 {
		return ""
	}
	parts := strings.Split(strings.TrimSuffix(leaf, "/"), "/")
	if len(parts) > 12 {
		return ""
	}
	var target *url.URL
	for i, part := range parts {
		fields := strings.Split(part, "!")
		sig, data, ok := strings.Cut(fields[0], ".")
		b, err := base64.RawURLEncoding.DecodeString(data)
		if !ok || err != nil || len(b) < 2 || !hmac.Equal([]byte(sig), []byte(l.signature(string(b)))) {
			return ""
		}
		base, ref, ok := strings.Cut(string(b[1:]), "\x00")
		if !ok || (i < len(parts)-1 && b[0] != 'b') {
			return ""
		}
		if target == nil {
			target, err = url.Parse(base)
			if err != nil {
				return ""
			}
		}
		args := fields[1:]
		valid := true
		if b[0] == 't' {
			ref = variable.ReplaceAllStringFunc(ref, func(token string) string {
				if token == "$$" {
					return "$"
				}
				if len(args) == 0 || !parameter.MatchString(args[0]) {
					valid = false
					return ""
				}
				val := args[0]
				args = args[1:]
				return val
			})
		}
		if !valid || len(args) != 0 {
			return ""
		}
		target, err = target.Parse(ref)
		if err != nil || len(target.String()) > 8192 || !l.allowed(target.String()) {
			return ""
		}
	}
	return target.String()
}

// Preserve XML namespace prefixes, including those used by DRM metadata.
func prefixed(n xml.Name) xml.Name {
	if n.Space != "" {
		n.Local = n.Space + ":" + n.Local
		n.Space = ""
	}
	return n
}

func (l *Route) rewriteMPD(src []byte, base string) ([]byte, error) {
	d := xml.NewDecoder(bytes.NewReader(src))
	var buf bytes.Buffer
	enc := xml.NewEncoder(&buf)
	depth := 0
	root := false
	for {
		token, err := d.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil || buf.Len() > 4*maxMPD {
			return nil, errMPD
		}
		switch t := token.(type) {
		case xml.StartElement:
			name := t.Name.Local
			if depth == 0 {
				if root || name != "MPD" {
					return nil, errMPD
				}
				root = true
			}
			depth++
			if depth > 64 {
				return nil, errMPD
			}
			t.Name = prefixed(t.Name)
			for i := range t.Attr {
				a := &t.Attr[i]
				a.Name = prefixed(a.Name)
				if a.Name.Local == "xml:base" || a.Name.Local == "xlink:href" {
					return nil, errMPD
				}
				switch a.Name.Local {
				case "media", "initialization", "index", "sourceURL", "bitstreamSwitching":
					if name == "SegmentTemplate" || name == "SegmentURL" || name == "Initialization" || name == "RepresentationIndex" || name == "BitstreamSwitching" {
						a.Value, err = l.dashLink(base, a.Value, false, name == "SegmentTemplate")
						if err != nil {
							return nil, err
						}
					}
				}
			}
			if name == "BaseURL" || name == "Location" || name == "PatchLocation" {
				var text strings.Builder
				for {
					child, e := d.RawToken()
					if e != nil {
						return nil, errMPD
					}
					if end, ok := child.(xml.EndElement); ok && prefixed(end.Name) == t.Name {
						break
					}
					switch v := child.(type) {
					case xml.CharData:
						text.Write(v)
					case xml.Comment:
					default:
						return nil, errMPD
					}
				}
				depth--
				// Refresh through the original endpoint with the same request headers.
				if name != "BaseURL" {
					continue
				}
				link, e := l.dashLink(base, strings.TrimSpace(text.String()), true, false)
				if e != nil || enc.EncodeElement(link, t) != nil {
					return nil, errMPD
				}
				continue
			}
			token = t
		case xml.EndElement:
			depth--
			t.Name = prefixed(t.Name)
			token = t
		case xml.Directive:
			return nil, errMPD
		case xml.CharData:
			if depth == 0 && len(bytes.TrimSpace(t)) != 0 {
				return nil, errMPD
			}
		}
		if err := enc.EncodeToken(token); err != nil {
			return nil, errMPD
		}
	}
	if !root || depth != 0 || enc.Close() != nil {
		return nil, errMPD
	}
	return buf.Bytes(), nil
}

func (l *Route) ServeDASH(w http.ResponseWriter, r *http.Request, leaf string) {
	if leaf != "stream.mpd" {
		raw := l.dashTarget(leaf)
		if raw == "" {
			http.NotFound(w, r)
			return
		}
		// Use the same seek and interrupted-range recovery as progressive media.
		child := *l
		child.source = raw
		child.Serve(w, r, child.root)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), r.Method, l.source, nil)
	if err != nil || !l.allowed(l.source) {
		http.NotFound(w, r)
		return
	}
	for k, v := range l.headers {
		req.Header.Set(k, v)
	}
	resp, err := l.fetch(req, 2)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/dash+xml")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	src, err := io.ReadAll(io.LimitReader(resp.Body, maxMPD+1))
	if err != nil || len(src) > maxMPD {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	base := req.URL
	if resp.Request != nil && resp.Request.URL != nil {
		base = resp.Request.URL
	}
	body, err := l.rewriteMPD(bytes.TrimPrefix(src, []byte("\xef\xbb\xbf")), base.String())
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	w.Write(body)
}
