package main

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Adapted from MyDouyin b832a7eb AppViewModel.lowerResolutionQuality
// (Apache-2.0). A label can also be a portrait or landscape frame size.
var vodDimensions = regexp.MustCompile(`(?i)([0-9]{3,4})\s*[x×]\s*([0-9]{3,4})`)
var vodResolution = regexp.MustCompile(`(^|[^0-9])([0-9]{3,4})(P|I|$|[^0-9A-Z])`)
var vodKResolution = regexp.MustCompile(`(^|[^0-9])([248])K([^A-Z]|$)`)

func vodQualityLines(label string) int {
	if dims := vodDimensions.FindStringSubmatch(label); dims != nil {
		w, _ := strconv.Atoi(dims[1])
		h, _ := strconv.Atoi(dims[2])
		return min(w, h)
	}
	upper := strings.ToUpper(label)
	if m := vodKResolution.FindStringSubmatch(upper); m != nil {
		switch m[2] {
		case "8":
			return 4320
		case "4":
			return 2160
		case "2":
			return 1440
		}
	}
	if m := vodResolution.FindStringSubmatch(upper); m != nil {
		lines, _ := strconv.Atoi(m[2])
		if m[3] == "P" || m[3] == "I" {
			return lines
		}
		// Bare numbers can be bit rates or route IDs. Accept known resolutions.
		switch lines {
		case 144, 240, 270, 288, 360, 432, 480, 540, 576, 720, 900, 1080, 1440, 2160, 4320:
			return lines
		}
	}
	return 0
}

type vodLowerChoice struct {
	raw   string
	lines int
}

// Only offer addresses already admitted to the quality menu. Never send
// signed URLs or labels to the decoder. Keep the menu itself unchanged.
func (r *vodRecovery) lowerChoices(actual int) []vodLowerChoice {
	if r == nil || r.resolver == nil || r.resolver.selected == "" {
		return nil
	}
	res := r.resolver
	ceiling := vodQualityLines(res.qualityLabel())
	if ceiling == 0 {
		ceiling = actual
	}
	var choices []vodLowerChoice
	for _, q := range res.choices {
		lines := vodQualityLines(q.Name)
		if lines == 0 || lines >= ceiling || q.URL == res.selected {
			continue
		}
		clean, _ := playbackAddress(q.URL)
		if clean == "" || r.seen[androidMediaKey(clean)] {
			continue
		}
		choices = append(choices, vodLowerChoice{q.URL, lines})
	}
	sort.SliceStable(choices, func(i, j int) bool { return choices[i].lines > choices[j].lines })
	return choices
}

// A known active label can be compared in Go (-1). For automatic quality,
// Media3 must confirm that its failed format exceeds the lowest candidate.
func (r *vodRecovery) qualityFloor() int {
	choices := r.lowerChoices(16385)
	if len(choices) == 0 {
		return 0
	}
	if vodQualityLines(r.resolver.qualityLabel()) > 0 {
		return -1
	}
	return choices[len(choices)-1].lines
}

func (r *vodRecovery) queueLowerQuality(actual int) bool {
	choices := r.lowerChoices(actual)
	if len(choices) == 0 {
		return false
	}
	urls := make([]string, len(choices))
	for i, q := range choices {
		urls[i] = q.raw
	}
	r.resolver.reply.urls = urls
	r.lowering = true
	return true
}

const vodLowerPrefix = "Media3 ERROR_CODE_DECODING_FAILED lower_quality "

func vodFailedLines(reason string) (int, bool) {
	v, ok := strings.CutPrefix(reason, vodLowerPrefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 0 && n <= 16384
}
