// Adapted from MyDouyin internal/tvbox/merge.go (Apache-2.0).
// https://github.com/margbug01/MyDouyin/blob/main/internal/tvbox/merge.go
// Source blob 5ee01a6fb63cbb7aed1cb0d5a72bb5d9b3d4454d. See third_party/mydouyin/LICENSE.
// GoTube keeps unknown bracketed subtitles and applies its own year/type filters.
package main

import (
	"cmp"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"regexp"
	"slices"
	"strings"
)

var (
	// Playback matching is stricter than search: strip only explicit suffixes.
	playbackTags = regexp.MustCompile(`(?i)(?:[\s【（(\[]+(?:4k|2160p|1080p|720p|hd|bd|国语版?|粤语版?|蓝光|高清|超清|中字)[\s】）)\]]*)+$`)
)

func normalizeSearchTitle(title string) string { return tvbox.ManagedTitle(title) }

func playbackTitleKey(title string) string {
	return watchTitleKey(playbackTags.ReplaceAllString(strings.TrimSpace(title), ""))
}

func titleRank(key, q string) int { return tvbox.TitleRank(key, q) }

func rankTVBoxGroups(groups []searchGroup, query string) {
	q := normalizeSearchTitle(query)
	if q == "" || len(groups) < 2 {
		return
	}
	ranks := make(map[string]int, len(groups))
	for _, g := range groups {
		if len(g.items) > 0 {
			ranks[g.key] = titleRank(normalizeSearchTitle(g.items[0].Title), q)
		}
	}
	slices.SortStableFunc(groups, func(a, b searchGroup) int {
		if n := cmp.Compare(ranks[a.key], ranks[b.key]); n != 0 {
			return n
		}
		return cmp.Compare(len(b.items), len(a.items))
	})
}
