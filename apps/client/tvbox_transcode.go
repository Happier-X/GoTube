// Adapted from MyDouyin ce63a428cf4f app/tv_player.go (Apache-2.0).
// See internal/mytv/NOTICE.
package main

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

var (
	tvEpSizePrefixRe = regexp.MustCompile(`^\s*[\[【]\s*\d+(?:\.\d+)?\s*(?:TB|GB|MB|KB|T|G|M|K)\s*[\]】]\s*`)
	tvEpTrailTagRe   = regexp.MustCompile(`\s*【[^】]*】\s*$`)
	tvEpExtRe        = regexp.MustCompile(`(?i)\.(?:mp4|mkv|avi|ts|mov|flv|wmv|rmvb|webm|m4v|iso|mp3|zip)$`)
	tvEpCopySuffixRe = regexp.MustCompile(`\s*[(（]\d+[)）]\s*$`)
	tvEpSeasonEpRe   = regexp.MustCompile(`(?i)(?:^|[.\s_\-\[(])S(\d{1,2})E(\d{1,4})(?:$|[.\s_\-\])])`)
	tvEpShortEpRe    = regexp.MustCompile(`(?i)^(?:EP?|第)\s*(\d{1,4})(?:\s*集)?(?:$|[.\s_\-])`)
	tvEpLeadNumRe    = regexp.MustCompile(`^(\d{1,4})(?:$|[.\s_\-])`)
	tvOriginalRoute  = regexp.MustCompile(`原[画畫]|直[链鏈连連]`)
	tvEpExtraRe      = regexp.MustCompile(`(?i)预告|預告|花絮|片段|片花|番外|彩蛋|特别篇|特別篇|试看|試看|TRAILER|PREVIEW|PART[ ._-]*[0-9]|[（(【\[][上中下](?:集|篇|部|半)?[）)】\]]|[0-9]集?(?:[上中下]|[ ]*(?:` + episodeRangeSeparator + `)[ ]*(?:第|EP?)?[0-9])`)
)

func tvCleanEpisodeRaw(raw string) string {
	s := strings.TrimSpace(raw)
	s = tvEpSizePrefixRe.ReplaceAllString(s, "")
	s = tvEpTrailTagRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	hadExt := tvEpExtRe.MatchString(s)
	s = tvEpExtRe.ReplaceAllString(s, "")
	if hadExt {
		s = tvEpCopySuffixRe.ReplaceAllString(s, "")
	}
	s = strings.TrimSpace(s)
	if s == "" {
		return raw
	}
	return s
}
func tvEpisodeNumbers(name string) (season, episode int) {
	name = episodeLabelNotation(name)
	if m := tvEpSeasonEpRe.FindStringSubmatch(name); m != nil {
		season, _ = strconv.Atoi(m[1])
		episode, _ = strconv.Atoi(m[2])
	} else if m := tvEpShortEpRe.FindStringSubmatch(name); m != nil {
		episode, _ = strconv.Atoi(m[1])
	} else if m := tvEpLeadNumRe.FindStringSubmatch(name); m != nil && len(m[1]) <= 3 {
		episode, _ = strconv.Atoi(m[1])
	}
	return season, episode
}
func tvTranscodeRoute(flag string) bool {
	name, _, _ := strings.Cut(flag, "#")
	return strings.Contains(name, "转码") || strings.Contains(name, "轉碼") || strings.HasSuffix(name, "智") && tvbox.MatchesPanApp(name, "夸克")
}

// Do not infer an episode from its position. A season-less label can match
// a numbered file only when that number occurs once on the target route.
func matchingVODEpisode(src tvbox.Episode, dst tvbox.PlayRoute, movie bool) (tvbox.Episode, bool) {
	if src.GeneratedName || strings.TrimSpace(src.Name) == "" {
		return tvbox.Episode{}, false
	}
	name := tvCleanEpisodeRaw(src.Name)
	key := vodLabel(src)
	season, number := tvEpisodeNumbers(name)
	var hit tvbox.Episode
	extra := tvEpExtraRe.MatchString(src.Name) || bonusEpisode(name)
	for _, ep := range dst.Episodes {
		if ep.GeneratedName || ep.URL == "" || strings.TrimSpace(ep.Name) == "" {
			continue
		}
		other := tvCleanEpisodeRaw(ep.Name)
		if extra || tvEpExtraRe.MatchString(ep.Name) || bonusEpisode(other) {
			// Cleaning trailing tags can turn the two halves of an episode
			// (or its preview and the main feature) into identical names.
			if !strings.EqualFold(strings.TrimSpace(src.Name), strings.TrimSpace(ep.Name)) {
				continue
			}
		}
		s, n := tvEpisodeNumbers(other)
		if season != 0 && s != 0 && season != s {
			continue
		}
		// Exact spelling cannot break a tie between equivalent labels such
		// as 第2集 and 第02集. Both candidates represent the same number.
		if strings.EqualFold(other, name) || key != "" && vodLabel(ep) == key || number > 0 && number == n {
			if hit.URL != "" {
				return tvbox.Episode{}, false
			}
			hit = ep
		}
	}
	if hit.URL != "" {
		return hit, true
	}
	if movie && !extra && len(dst.Episodes) == 1 && !dst.Episodes[0].GeneratedName && dst.Episodes[0].URL != "" && !tvEpExtraRe.MatchString(dst.Episodes[0].Name) {
		for _, v := range []string{name, tvCleanEpisodeRaw(dst.Episodes[0].Name)} {
			if strings.TrimSpace(v) == "" || bonusEpisode(v) || numberedEpisode(v) != "" || tvEpShortEpRe.MatchString(v) || tvEpSeasonEpRe.MatchString(v) || tvEpLeadNumRe.MatchString(v) {
				return tvbox.Episode{}, false
			}
		}
		return dst.Episodes[0], true
	}
	return tvbox.Episode{}, false
}

func tvOriginalQuality(flag string) bool {
	name, _, _ := strings.Cut(flag, "#")
	return tvOriginalRoute.MatchString(name) && !tvTranscodeRoute(flag)
}

func preferredTranscode(routes []tvbox.PlayRoute, flag string, matches []tvbox.Episode) int {
	if !tvOriginalQuality(flag) {
		return -1
	}
	name, group, _ := strings.Cut(flag, "#")
	bare := strings.Trim(tvOriginalRoute.ReplaceAllString(name, ""), " /、-_") == ""
	index := -1
	for i, r := range routes {
		target, other, _ := strings.Cut(r.Flag, "#")
		if !tvTranscodeRoute(r.Flag) || group != "" && other != "" && group != other || !bare && !tvbox.MatchesPanApp(target, name) {
			continue
		}
		if matches[i].URL == "" {
			continue
		}
		if !bare {
			return i
		}
		if index >= 0 {
			return -1
		}
		index = i
	}
	return index
}
