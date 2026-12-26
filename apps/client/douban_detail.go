package main

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (info doubanInfo) posterURL() string {
	return firstNonempty(info.CoverURL, info.Pic.Large, info.Pic.Normal)
}

func normalizeDoubanTitle(value string) string {
	value = strings.ToLower(strings.TrimSpace(value))
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '·' || r == ':' || r == '：' || r == '-' || r == '—' || r == '_' || r == '.' {
			return -1
		}
		return r
	}, value)
}

func pickDoubanSource(items []searchResult, title, year string) (searchResult, bool) {
	target := normalizeDoubanTitle(title)
	var exact, partial []searchResult
	for _, item := range items {
		if item.Source == "" || item.ID == "" || len(item.Episodes) == 0 {
			continue
		}
		name := normalizeDoubanTitle(item.Title)
		if name == target {
			exact = append(exact, item)
		} else if name != "" && target != "" && (strings.Contains(name, target) || strings.Contains(target, name)) {
			partial = append(partial, item)
		}
	}
	candidates := exact
	if len(candidates) == 0 {
		candidates = partial
	}
	if len(candidates) == 0 {
		return searchResult{}, false
	}
	slices.SortStableFunc(candidates, func(a, b searchResult) int {
		yearA, yearB := 0, 0
		if year != "" && a.Year == year {
			yearA = 1
		}
		if year != "" && b.Year == year {
			yearB = 1
		}
		if yearA != yearB {
			return yearB - yearA
		}
		if a.Weight != b.Weight {
			if a.Weight > b.Weight {
				return -1
			}
			return 1
		}
		return len(b.Episodes) - len(a.Episodes)
	})
	return candidates[0], true
}

func (a *app) doubanDetailPage(id string) {
	a.catalogDetail(id, doubanInfo{})
}

func (a *app) catalogDetail(id string, initial doubanInfo) {
	reload := ui.NewSignal(0)
	ui.Dynamic(func() {
		reload.Get()
		info := ui.NewSignal[*doubanInfo](nil)
		problem := ui.NewSignal[error](nil)
		if id == "" {
			info.Set(&initial)
		} else {
			a.load(func(ctx context.Context, client *apiClient) func() {
				data, err := requestJSON[doubanInfo](ctx, client, "/api/douban/detail?id="+url.QueryEscape(id))
				return func() {
					if err != nil {
						problem.Set(err)
						return
					}
					info.Set(&data)
				}
			})
		}
		ui.Dynamic(func() {
			data, err := info.Get(), problem.Get()
			if data != nil && strings.TrimSpace(data.Title) == "" {
				err = fmt.Errorf("影片缺少标题")
			}
			switch {
			case err != nil:
				ui.Column().Style(pageStyle).Children(func() {
					ui.Text(humanError(err)).Style(dangerStyle)
					ui.Button("重试").Style(touchStyle).OnClick(func() { reload.Set(reload.Peek() + 1) })
				})
			case data == nil:
				ui.Text("正在加载详情…").Style(mutedStyle, s.Padding(16))
			default:
				a.matchCatalogSource(id, data)
			}
		})
	})
}

func (a *app) matchCatalogSource(id string, data *doubanInfo) {
	title := strings.TrimSpace(data.Title)
	result := ui.NewSignal[*searchResult](nil)
	searching := ui.NewSignal(true)
	expanded := ui.NewSignal(false)
	var sources []searchResult
	choose := func(item searchResult) {
		item.Title = title
		item.Poster = firstNonempty(data.posterURL(), item.Poster)
		item.Year = firstNonempty(data.Year, item.Year)
		item.Desc = firstNonempty(plainDescription(data.Intro), item.Desc)
		if n, err := strconv.ParseInt(id, 10, 64); err == nil {
			item.DoubanID = n
		}

		result.Set(&item)
	}
	ui.Dynamic(func() {
		if detail := result.Get(); detail != nil {
			a.renderDetail(detail, data, expanded, func() {
				sourceChoices(detail, sources, choose)
			})
			return
		}
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
				catalogHeader(title, data.posterURL(), data.Year, data.Subtitle, data.EpisodeInfo, data)
				ui.Dynamic(func() {
					if searching.Get() {
						ui.Text("正在匹配片源…").Style(mutedStyle)
					} else {
						ui.Text("未匹配到可播放片源").Style(mutedStyle)
						ui.PrimaryButton("搜索片源").Style(touchStyle).OnClick(func() { a.searchFromHome(title) })
					}
				})
				catalogSynopsis(plainDescription(data.Intro), expanded)
				catalogCredits(data)
			})
		})
	})
	a.load(func(ctx context.Context, client *apiClient) func() {
		matches, _ := client.searchScoped(ctx, title, false)
		best, ok := pickDoubanSource(matches, title, data.Year)
		return func() {
			if !ok {
				searching.Set(false)
				return
			}
			sources = matches
			choose(best)
		}
	})
}
