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
	reload := ui.NewSignal(0)
	ui.Dynamic(func() {
		reload.Get()
		result := ui.NewSignal[*searchResult](nil)
		info := ui.NewSignal[*doubanInfo](nil)
		problem := ui.NewSignal[error](nil)
		a.load(func(ctx context.Context, client *apiClient) func() {
			data, err := requestJSON[doubanInfo](ctx, client, "/api/douban/detail?id="+url.QueryEscape(id))
			if err != nil {
				return func() { problem.Set(err) }
			}
			title := strings.TrimSpace(data.Title)
			if title == "" {
				return func() { info.Set(&data); problem.Set(fmt.Errorf("豆瓣条目缺少标题")) }
			}
			matches, _ := client.searchScoped(ctx, title, false)
			best, ok := pickDoubanSource(matches, title, data.Year)
			return func() {
				if !ok {
					info.Set(&data)
					return
				}
				best.Title = firstNonempty(title, best.Title)
				best.Poster = firstNonempty(data.posterURL(), best.Poster)
				best.Year = firstNonempty(data.Year, best.Year)
				best.Desc = firstNonempty(plainDescription(data.Intro), best.Desc)
				if n, err := strconv.ParseInt(id, 10, 64); err == nil {
					best.DoubanID = n
				}
				result.Set(&best)
			}
		})
		ui.Dynamic(func() {
			detail, data, err := result.Get(), info.Get(), problem.Get()
			switch {
			case err != nil && detail == nil && data == nil:
				ui.Column().Style(pageStyle).Children(func() {
					ui.Text(humanError(err)).Style(dangerStyle)
					ui.Button("重试").Style(touchStyle).OnClick(func() { reload.Set(reload.Peek() + 1) })
				})
			case detail != nil:
				a.detailBody(detail)
			case data != nil:
				a.doubanUnmatched(data)
			default:
				ui.Text("正在加载详情…").Style(mutedStyle, s.Padding(16))
			}
		})
	})
}

func (a *app) doubanUnmatched(info *doubanInfo) {
	meta := strings.TrimSpace(info.Year + " · " + info.Subtitle)
	ui.ScrollView().Style(scrollBodyStyle).Children(func() {
		ui.Column().Style(pageStyle).Children(func() {
			a.mediaRow(info.Title, meta, info.posterURL(), nil)
			for _, line := range info.lines() {
				ui.Text(line)
			}
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.PrimaryButton("搜索片源").Style(touchStyle).OnClick(func() { a.searchFromHome(info.Title) })
				ui.Button("返回").Style(touchStyle).OnClick(a.androidBack)
			})
		})
	})
}
