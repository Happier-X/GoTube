package main

import (
	"bytes"
	"slices"

	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
	"golang.org/x/net/html"
)

type customCategory struct{ Name, Type, Query string }

func enabledCategories(items []customCategory) []customCategory {
	var valid []customCategory
	for _, v := range items {
		if (v.Type == "movie" || v.Type == "tv") && strings.TrimSpace(v.Query) != "" {
			valid = append(valid, v)
		}
	}
	return valid
}

// Legacy servers publish categories in the document head.
func publicCategories(document []byte) []customCategory {
	items, _, _ := siteCategories(document)
	return items
}
func siteCategories(document []byte) ([]customCategory, []string, bool) {
	z := html.NewTokenizer(bytes.NewReader(document))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return nil, nil, false
		case html.StartTagToken:
			name, _ := z.TagName()
			if string(name) == "body" {
				return nil, nil, false
			}
			if string(name) != "script" || z.Next() != html.TextToken {
				continue
			}
			raw, ok := strings.CutPrefix(strings.TrimSpace(string(z.Text())), "window.RUNTIME_CONFIG = ")
			if !ok {
				continue
			}
			var data struct {
				Voice      string           `json:"VOICE_CHAT_STRATEGY"`
				Categories []customCategory `json:"CUSTOM_CATEGORIES"`
				Special    []string         `json:"SPECIAL_SOURCE_APIS"`
			}
			if json.Unmarshal([]byte(strings.TrimSuffix(raw, ";")), &data) != nil {
				return nil, nil, false
			}
			if data.Special == nil {
				data.Special = []string{}
			}
			return enabledCategories(data.Categories), data.Special, data.Voice == "server-only"
		}
	}
}

func (a *app) customPage() {
	a.browseShell("自定义", func(scroll *ui.ScrollState) {
		items := a.categories.Peek()
		if len(items) == 0 {
			ui.Text("暂无自定义分类")
			return
		}
		labels := []string{}
		for _, v := range items {
			label := "电影"
			if v.Type == "tv" {
				label = "电视剧"
			}
			if !slices.Contains(labels, label) {
				labels = append(labels, label)
			}
		}
		ui.Text("自定义").Style(titleStyle, s.FontSize(24))
		ui.Text("来自豆瓣的精选内容").Style(mutedStyle)
		kind := ui.NewSignal(labels[0])
		categoryStrip("分类", labels, kind)
		ui.Dynamic(func() {
			var names []string
			var options []customCategory
			for _, v := range items {
				if (kind.Get() == "电视剧") == (v.Type == "tv") {
					names = append(names, firstNonempty(v.Name, v.Query))
					options = append(options, v)
				}
			}
			selected := ui.NewSignal(names[0])
			categoryStrip("类型", names, selected)
			ui.Dynamic(func() {
				item := options[slices.Index(names, selected.Get())]
				a.doubanFeed(scroll, func(n int) string {
					return "/api/douban?" + url.Values{"type": {item.Type}, "tag": {item.Query}, "pageSize": {"25"}, "pageStart": {strconv.Itoa(n)}}.Encode()
				})
			})
		})
	})
}

// SearchPageClient counts distinct source names. For equal frequencies
// the first non-empty episode count wins, in source order.
func aggregateBadges(sources []searchResult, year string) phoneBadges {
	names := map[string]bool{}
	counts := map[int]int{}
	var episodeOrder []int
	for _, s := range sources {
		if s.SourceName != "" {
			names[s.SourceName] = true
		}
		if n := len(s.Episodes); n > 0 {
			if counts[n] == 0 {
				episodeOrder = append(episodeOrder, n)
			}
			counts[n]++
		}
	}
	// Older responses can carry only source keys. Keep the picker
	// discoverable without counting a mixture of keys and display names.
	if len(names) == 0 {
		for _, s := range sources {
			if s.Source != "" {
				names[s.Source] = true
			}
		}
	}
	b := phoneBadges{year: year}
	if len(names) > 0 {
		b.source = fmt.Sprintf("%d 个片源", len(names))
	}
	bestCount := 0
	for _, n := range episodeOrder {
		if counts[n] > bestCount {
			b.episodes = n
			bestCount = counts[n]
		}
	}
	return b
}

func findSearchGroup(groups []searchGroup, target searchResult) (searchGroup, bool) {
	if target.Source != "" || target.ID != "" {
		for _, group := range groups {
			for _, item := range group.items {
				if item.Source == target.Source && item.ID == target.ID {
					return group, true
				}
			}
		}
	}
	key := searchGroupKey(target)
	for _, group := range groups {
		if group.key == key {
			return group, true
		}
	}
	for _, group := range groups {
		for _, item := range group.items {
			if item.SourceName == target.SourceName && item.Title == target.Title && item.Year == target.Year {
				return group, true
			}
		}
	}
	return searchGroup{}, false
}

func (a *app) mobileResults(matches, all []searchResult) {
	groups := aggregateSearchGroups(all)
	selected := make([]searchGroup, 0, len(matches))
	seen := map[string]bool{}
	for _, match := range matches {
		group, ok := findSearchGroup(groups, match)
		if !ok {
			selected = append(selected, searchGroup{key: fmt.Sprintf("single-%d", len(selected)), items: []searchResult{match}})
			continue
		}
		if seen[group.key] {
			continue
		}
		seen[group.key] = true
		selected = append(selected, group)
	}
	a.mobileGroupResults(selected)
}

func (a *app) mobileGroupResults(groups []searchGroup) {
	a.mobileGroupCards(groups, a.mobileSourcePicker())
}

func (a *app) mobileGroupCards(groups []searchGroup, choose func([]searchResult)) {
	posterGrid(groups, 8, func(group searchGroup) {
		if len(group.items) == 0 {
			return
		}
		item := group.items[0]
		sources := group.items
		if len(sources) < 2 {
			a.resultCard(item)
			return
		}
		pick := func() { choose(sources) }
		badges := aggregateBadges(sources, item.Year)
		if hasBuiltin(sources) {
			badges.card(item.Title, item.Year, item.Poster, 2.0/3, -1, pick)
			return
		}
		aggregate := searchResult{aggregate: true, Title: item.Title, Poster: item.Poster, Year: item.Year, Remarks: badges.source}
		play := func() {
			best, ok := a.api.speeds.watchSource(sources, item)
			if !ok {
				pick()
				return
			}
			a.openWatch(best, false)
		}
		badges.card(item.Title, item.Year, item.Poster, 2.0/3, -1, play, a.holdCard(aggregate, false, pick))
	})
}

// Keep the sheet mounted when a slower source adds another batch of cards.
func (a *app) mobileSourcePicker() func([]searchResult) {
	open := ui.NewSignal(false)
	var choices []searchResult
	mobile.Sheet(open, mobile.SheetOptions{Label: "选择片源", Detents: []float32{.6, .9}}, func() {
		if len(choices) == 0 {
			return
		}
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
				ui.Text(choices[0].Title).Style(titleStyle)
				if choices[0].builtin == nil {
					a.aiButton(&choices[0], 0)
				}
				for _, v := range choices {
					label := searchSource(v)
					if v.Remarks != "" {
						label += " · " + v.Remarks
					}
					ui.Button(label).Style(touchStyle, s.Width(s.Fill)).OnClick(func() { open.Set(false); a.openSearchChoice(v, choices) })
				}
			})
		})
	})
	return func(items []searchResult) {
		choices = items
		open.Set(len(items) > 0)
	}
}
