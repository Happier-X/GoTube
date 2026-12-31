package main

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (info doubanInfo) posterURL() string {
	// The list and detail header both display a 360px bitmap. Reuse the
	// list's normal URL and cache entry when richer metadata arrives.
	for _, raw := range []string{info.Pic.Normal, info.CoverURL, info.Pic.Large} {
		if url := strings.TrimSpace(raw); isAllowedPlaybackURL(url) {
			return url
		}
	}
	return ""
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
	return sourceSpeeds(nil).pick(items, title, year)
}

func catalogCandidate(v searchResult, target string, id int64) bool {
	if v.Source == "" || v.ID == "" || len(v.Episodes) == 0 || (id > 0 && v.DoubanID > 0 && id != v.DoubanID) {
		return false
	}
	name := normalizeDoubanTitle(v.Title)
	return name != "" && target != "" && (strings.Contains(name, target) || strings.Contains(target, name))
}

func (speeds sourceSpeeds) pick(items []searchResult, title, year string) (searchResult, bool) {
	target := normalizeDoubanTitle(title)
	var exact, partial []searchResult
	for _, item := range items {
		if item.Source == "" || item.ID == "" || len(item.Episodes) == 0 ||
			(knownYear(year) && knownYear(item.Year) && year != item.Year) {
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
	return speeds.rankSources(candidates, year), true
}

func (speeds sourceSpeeds) rankSources(candidates []searchResult, year string) searchResult {
	now := time.Now()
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
		if x, y := speeds.playbackCost(a, now), speeds.playbackCost(b, now); x != y {
			if x < y {
				return -1
			}
			return 1
		}
		if a.Weight != b.Weight {
			if a.Weight > b.Weight {
				return -1
			}
			return 1
		}
		return len(b.Episodes) - len(a.Episodes)
	})
	return candidates[0]
}

type catalogCard struct {
	data  doubanInfo
	saved time.Time
	full  bool
}

func (c *apiClient) rememberCatalogCard(id string, data doubanInfo, full bool) {
	if id == "" || strings.TrimSpace(data.Title) == "" {
		return
	}
	if c.catalogCards == nil {
		c.catalogCards = make(map[string]catalogCard)
	}
	if old, ok := c.catalogCards[id]; ok {
		if !full && old.full && recent(time.Now(), old.saved, 15*time.Minute) {
			return
		}
	} else if len(c.catalogCards) >= 32 {
		oldest := ""
		for key, card := range c.catalogCards {
			if oldest == "" || card.saved.Before(c.catalogCards[oldest].saved) {
				oldest = key
			}
		}
		delete(c.catalogCards, oldest)
	}
	c.catalogCards[id] = catalogCard{data, time.Now(), full}
}

func (a *app) openCatalogCard(id string, data doubanInfo) {
	if a.mobileConfig != nil {
		a.api.rememberCatalogCard(id, data, false)
	}
	a.openDetail("douban", id)
}

func (a *app) catalogDetail(id string, initial doubanInfo, active func() bool) {
	reload := ui.NewSignal(0)
	ui.Dynamic(func() {
		reload.Get()
		info := ui.NewSignal[*doubanInfo](nil)
		// Only a change of identity restarts search. Poster, synopsis and cast
		// updates must not rebuild the player's source or episode selection.
		identity := ui.NewSignal[*doubanInfo](nil)
		problem := ui.NewSignal[error](nil)
		show := func(data *doubanInfo) {
			previous := identity.Peek()
			info.Set(data)
			if previous == nil || normalizeDoubanTitle(previous.Title) != normalizeDoubanTitle(data.Title) ||
				(knownYear(previous.Year) && knownYear(data.Year) && previous.Year != data.Year) {
				identity.Set(data)
			}
		}
		card := a.api.catalogCards[id]
		fresh := recent(time.Now(), card.saved, 15*time.Minute)
		if id == "" {
			show(&initial)
		} else if fresh {
			show(&card.data)
		}
		if id != "" && !(fresh && card.full) {
			a.load(func(ctx context.Context, client *apiClient) func() {
				data, err := client.subjectInfo(ctx, id)
				return func() {
					if err == nil && strings.TrimSpace(data.Title) == "" {
						err = fmt.Errorf("影片缺少标题")
					}
					if err != nil {
						if identity.Peek() == nil {
							problem.Set(err)
						}
						return
					}
					if fresh {
						data.Year = firstNonempty(data.Year, card.data.Year)
						data.CoverURL = firstNonempty(data.posterURL(), card.data.posterURL())
					}
					if a.mobileConfig != nil {
						client.rememberCatalogCard(id, data, true)
					}
					show(&data)
				}
			})
		}
		ui.Dynamic(func() {
			data, err := identity.Get(), problem.Get()
			if data != nil && strings.TrimSpace(data.Title) == "" {
				err = fmt.Errorf("影片缺少标题")
			}
			switch {
			case err != nil:
				if runtime.GOOS == "android" {
					a.androidPlaybackLoadingHeader(nil)
				}
				ui.Column().Style(pageStyle).Children(func() {
					ui.Text(humanError(err)).Style(dangerStyle)
					ui.Button("重试").Style(touchStyle).OnClick(func() { reload.Set(reload.Peek() + 1) })
				})
			case data == nil:
				if runtime.GOOS == "android" {
					a.watchLoading("", nil)
				}
				ui.Text("正在加载详情…").Style(mutedStyle, s.Padding(16))
			default:
				a.matchCatalogSource(id, info, active)
			}
		})
	})
}

// A partial title match can only be considered when all sources finish.
// A small window lets a burst of responses compete without waiting for
// timeouts on the rest of the sites.
func (speeds sourceSpeeds) catalogWait(best searchResult, title, year string, id int64) (time.Duration, bool) {
	if normalizeDoubanTitle(title) != normalizeDoubanTitle(best.Title) ||
		(knownYear(year) && knownYear(best.Year) && year != best.Year) ||
		(id > 0 && best.DoubanID > 0 && id != best.DoubanID) ||
		!(knownYear(year) && year == best.Year || id > 0 && id == best.DoubanID) {
		return 0, false
	}
	cost := speeds.playbackCost(best, time.Now())
	if cost < unknownStart {
		return 0, true
	}
	if cost > unknownStart {
		return 450 * time.Millisecond, true
	}
	return 120 * time.Millisecond, true
}

func (a *app) matchCatalogSource(id string, info *ui.Signal[*doubanInfo], active func() bool) {
	title := strings.TrimSpace(info.Peek().Title)
	result := ui.NewSignal[*searchResult](nil)
	searching := ui.NewSignal(true)
	searchProblem := ui.NewSignal("")
	expanded := ui.NewSignal(false)
	sources := ui.NewSignalFunc([]searchResult(nil), nil)
	targetID, _ := strconv.ParseInt(id, 10, 64)
	choose := func(item searchResult) {
		data := info.Peek()
		if runtime.GOOS == "android" {
			if !active() {
				return
			}
			if targetID > 0 {
				item.DoubanID = targetID
			}
			if knownYear(data.Year) {
				item.Year = data.Year
			}
			a.api.catalogMatches = sources.Peek()
			a.api.catalogPicked = detailPath(item.Source, item.ID)
			a.api.catalogPickedAt = time.Now()
			a.router.Replace(watchPath(item, false))
			return
		}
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
		if runtime.GOOS == "android" {
			if searching.Get() {
				a.watchLoading(title, nil)
				ui.Text("正在匹配片源…").Style(mutedStyle, s.Padding(0, 16))
				return
			}
			a.androidPlaybackLoadingHeader(nil)
		}
		if detail := result.Get(); detail != nil {
			a.renderDetail(detail, info, expanded, active, func() {
				ui.Dynamic(func() { sourceChoices(detail, sources.Get(), choose) })
			})
			return
		}
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
				ui.Dynamic(func() {
					data := info.Get()
					catalogHeader(title, data.posterURL(), data.Year, data.Subtitle, data.EpisodeInfo, data)
				})
				ui.Dynamic(func() {
					if searching.Get() {
						ui.Text("正在匹配片源…").Style(mutedStyle)
					} else {
						ui.Text(firstNonempty(searchProblem.Get(), "当前订阅未匹配到这部影片，可尝试其他片名")).Style(mutedStyle)
						if runtime.GOOS == "android" {
							if hint := a.api.sourceAvailabilityHint(); hint != "" {
								ui.Text(hint).Style(mutedStyle)
								ui.Button("查看播放设置").Style(touchStyle).OnClick(func() { a.router.Push("/settings") })
							}
						}
						ui.PrimaryButton("搜索片源").Style(touchStyle).OnClick(func() { a.searchFromHome(title) })
						a.localSourceAction(&searchResult{Title: title})
					}
				})
				ui.Dynamic(func() {
					data := info.Get()
					catalogSynopsis(plainDescription(data.Intro), expanded)
					catalogCredits(data)
				})
			})
		})
	})
	view := ui.Current()
	var cancelWait func()
	var pending searchResult
	ui.OnCleanup(func() {
		if cancelWait != nil {
			cancelWait()
		}
	})
	// Show an exact match as soon as it is usable. Later batches only add
	// choices, never reset the episode list or a user's explicit selection.
	update := func(matches []searchResult, done bool) {
		sources.Set(matches)
		if done {
			searching.Set(false)
		}
		if result.Peek() != nil {
			return
		}
		data := info.Peek()
		var best searchResult
		var ok bool
		if runtime.GOOS == "android" {
			best, ok = a.api.speeds.watchSource(matches, searchResult{Title: title, Year: data.Year, DoubanID: targetID})
		} else {
			best, ok = a.api.speeds.pick(matches, title, data.Year)
		}
		if !ok {
			return
		}
		if done {
			choose(best)
			return
		}
		delay, exact := a.api.speeds.catalogWait(best, title, data.Year, targetID)
		if !exact {
			return
		}
		if delay == 0 {
			choose(best)
			return
		}
		pending = best
		if cancelWait != nil {
			return
		}
		cancelWait = view.After(delay, func() {
			cancelWait = nil
			if _, ok := a.api.speeds.catalogWait(pending, title, info.Peek().Year, targetID); ok && result.Peek() == nil {
				choose(pending)
			}
		})
	}
	anchor := searchResult{Title: title, Year: info.Peek().Year, DoubanID: targetID}
	a.load(func(ctx context.Context, client *apiClient) func() {
		var matches []searchResult
		target := normalizeDoubanTitle(title)
		err := client.streamScoped(ctx, title, false, func(batch []searchResult) {
			var valid []searchResult
			for _, v := range batch {
				if runtime.GOOS == "android" {
					if watchCandidate(v, anchor) {
						valid = append(valid, v)
					}
				} else if catalogCandidate(v, target, targetID) {
					valid = append(valid, v)
				}
			}
			if len(valid) == 0 {
				return
			}
			matches = mergeSearchResults(matches, valid)
			snapshot := matches
			a.win.Update(func() {
				if ctx.Err() == nil && a.api == client {
					update(snapshot, false)
				}
			})
		})
		return func() {
			if err == context.DeadlineExceeded {
				searchProblem.Set("查找片源超时，请稍后重试")
			} else if err != nil {
				searchProblem.Set(playbackFailure(err, "片源搜索未完成，请检查网络后重试"))
			}
			update(matches, true)
		}
	})
}
