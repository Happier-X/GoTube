package lounge

import (
	"encoding/json"
	"maps"
	"regexp"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// The same two headers are checked again by the TV. Never pass through an
// arbitrary plugin map, credentials, or a Referer containing a query token.
func mediaHeader(key, value string) string {
	if len(value) == 0 || len(value) > 1024 || strings.TrimSpace(value) != value {
		return ""
	}
	for _, r := range value {
		if r < 32 || r > 126 {
			return ""
		}
	}
	switch strings.ToLower(key) {
	case "user-agent":
		return "User-Agent"
	case "referer":
		if PublicURL(value) && !strings.ContainsAny(value, "?#@") {
			return "Referer"
		}
	}
	return ""
}

// Site headers may authenticate the catalog itself. Only copy safe defaults
// that haven't been specified more precisely by the player or quality.
func addSiteHeaders(streams []stream, defaults map[string]string) {
	for k, v := range defaults {
		name := mediaHeader(k, v)
		if name == "" {
			continue
		}
		for i := range streams {
			if streams[i].Headers == nil {
				streams[i].Headers = map[string]string{}
			}
			if streams[i].Headers[name] == "" {
				streams[i].Headers[name] = v
			}
		}
	}
}

func streamHeaders(row map[string]any, base map[string]string) (map[string]string, bool) {
	if !directOnly(row) {
		return nil, false
	}
	headers := maps.Clone(base)
	for _, k := range []string{"header", "headers"} {
		raw := row[k]
		if raw == nil || raw == "" || raw == "0" {
			continue
		}
		fields, ok := raw.(map[string]any)
		if !ok {
			// Some sources JSON-encode the header object twice.
			s, ok := raw.(string)
			if !ok || json.Unmarshal([]byte(s), &fields) != nil || fields == nil {
				return nil, false
			}
		}
		if headers == nil {
			headers = map[string]string{}
		}
		for key, val := range fields {
			value, _ := val.(string)
			name := mediaHeader(key, value)
			if name == "" {
				return nil, false
			}
			headers[name] = value
		}
	}
	return headers, true
}

var inlineHeader = regexp.MustCompile(`@[a-zA-Z][a-zA-Z0-9_-]*=`)

func directStream(raw, name string, headers map[string]string) (stream, bool) {
	// Decode wrappers locally. The TV only receives a validated public URL.
	raw, inline := tvbox.PlaybackAddress(raw)
	if !PublicURL(raw) || inlineHeader.MatchString(raw) {
		return stream{}, false
	}
	if len(inline) > 0 {
		headers = maps.Clone(headers)
		if headers == nil {
			headers = map[string]string{}
		}
		for key, value := range inline {
			h := mediaHeader(key, value)
			if h == "" {
				return stream{}, false
			}
			headers[h] = value
		}
	}
	return stream{Name: label(name), URL: raw, Headers: headers}, true
}

var episodeNumber = regexp.MustCompile(`(?i)^(?:第\s*|ep?\s*|episode\s*)?0*([1-9][0-9]*)\s*(?:集|话|期)?$`)
var movieLabel = regexp.MustCompile(`(?i)^(?:正片|原画|高清|超清|蓝光|HD|SD|FHD|UHD|[248]K|(?:480|720|1080|2160)P)$`)

func episodeLabel(name string) string {
	name = strings.TrimSpace(name)
	if nums := episodeNumber.FindStringSubmatch(name); nums != nil {
		return nums[1]
	}
	return name
}

// Index the complete routes, including entries omitted from the TV list, so
// truncation cannot turn an ambiguous match into a unique one. Only expose
// already-issued IDs. No plugin invocation or media fetch happens here.
func linkRoutes(eps []episode, routes []tvbox.PlayRoute) {
	type match struct {
		route int
		label string
	}
	counts := map[match]int{}
	keys := make([]string, len(eps))
	direct := make([]bool, len(eps))
	movies := make([]bool, len(eps))
	for i, ep := range eps {
		if i == 0 || eps[i-1].Route != ep.Route {
			for _, e := range routes[ep.Route-1].Episodes {
				if !e.GeneratedName {
					counts[match{ep.Route, episodeLabel(label(e.Name))}]++
				}
			}
		}
		if !ep.generated && !tvbox.NetdiskLine(ep.Flag) {
			k := episodeLabel(ep.Name)
			if counts[match{ep.Route, k}] == 1 {
				keys[i] = k
				movies[i] = len(routes[ep.Route-1].Episodes) == 1 && movieLabel.MatchString(k)
				eps[i].matchKey, eps[i].movie = k, movies[i]
			}
		}
		st, ok := directStream(ep.value, "", nil)
		direct[i] = ok && tvbox.IsDirectMediaURL(st.URL)
	}
	for i, ep := range eps {
		if keys[i] == "" {
			continue
		}
		for off := 1; off < len(eps) && len(eps[i].Alternates) < 8; off++ {
			j := (i + off) % len(eps)
			other := &eps[j]
			if !direct[j] || other.Route == ep.Route {
				continue
			}
			if movies[i] && movies[j] || keys[i] == keys[j] {
				eps[i].Alternates = append(eps[i].Alternates, other.ID)
			}
		}
	}
}
