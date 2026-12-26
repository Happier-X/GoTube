package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"
)

const shortDramaSource = "short-drama"

type shortDramaProvider struct {
	Available bool   `json:"available"`
	Label     string `json:"label"`
}

type shortDramaItem struct {
	ID           string   `json:"id"`
	Provider     string   `json:"provider"`
	Title        string   `json:"title"`
	Cover        string   `json:"cover"`
	Description  string   `json:"description"`
	EpisodeCount int      `json:"episodeCount"`
	Subtitle     string   `json:"subtitle"`
	Score        string   `json:"score"`
	Author       string   `json:"author"`
	Category     string   `json:"category"`
	Tags         []string `json:"tags"`
}

type shortDramaEpisode struct {
	ID       string `json:"id"`
	Number   int    `json:"number"`
	Title    string `json:"title"`
	Cover    string `json:"cover"`
	Playable *bool  `json:"playable"`
	Token    string `json:"token"`
}

type shortDramaDetail struct {
	shortDramaItem
	Episodes []shortDramaEpisode `json:"episodes"`
	Related  []shortDramaItem    `json:"related"`
}

type shortDramaIndex struct {
	detail shortDramaDetail
	until  time.Time
}

func (c *apiClient) cachedDrama(provider, id string) *shortDramaIndex {
	c.mu.RLock()
	defer c.mu.RUnlock()
	entry := c.shortIndex
	if entry == nil || entry.detail.Provider != provider || entry.detail.ID != id || !time.Now().Before(entry.until) {
		return nil
	}
	return entry
}

type shortDramaFilterOption struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type shortDramaFilterRow struct {
	Key     string                   `json:"key"`
	Name    string                   `json:"name"`
	Options []shortDramaFilterOption `json:"options"`
}

type shortDramaPage struct {
	Items      []shortDramaItem `json:"items"`
	HasMore    bool             `json:"hasMore"`
	Cursor     string           `json:"cursor"`
	NextOffset int              `json:"nextOffset"`
}

type shortDramaPlayback struct {
	URL        string `json:"url"`
	Kind       string `json:"kind"`
	ProviderID string `json:"providerId"`
	Label      string `json:"label"`
}

type shortDramaEnvelope[T any] struct {
	Code  int    `json:"code"`
	Error string `json:"error"`
	Data  T      `json:"data"`
}

func shortDramaGet[T any](ctx context.Context, c *apiClient, params url.Values) (T, error) {
	var envelope shortDramaEnvelope[T]
	body, err := c.do(ctx, http.MethodGet, "/api/short-drama?"+params.Encode(), nil)
	if err != nil {
		return envelope.Data, err
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return envelope.Data, errors.New("短剧响应格式无效")
	}
	if envelope.Code != 200 {
		return envelope.Data, errors.New(firstNonempty(envelope.Error, "短剧数据获取失败"))
	}
	return envelope.Data, nil
}

func (c *apiClient) shortDramaStatus(ctx context.Context) (map[string]shortDramaProvider, error) {
	data, err := shortDramaGet[struct {
		Providers map[string]shortDramaProvider `json:"providers"`
	}](ctx, c, url.Values{"action": {"status"}})
	return data.Providers, err
}

func (c *apiClient) shortDramaPage(ctx context.Context, action, provider, query, area, year, sort, cursor string) (shortDramaPage, error) {
	params := url.Values{"action": {action}, "provider": {provider}}
	switch action {
	case "search":
		params.Set("q", query)
	case "filter":
		if provider == "dongpian" {
			if area != "" {
				params.Set("area", area)
			}
			if year != "" {
				params.Set("year", year)
			}
			if sort == "" {
				sort = "trending"
			}
			params.Set("sort", sort)
		}
	case "rank":
		params.Set("board", "hot")
	}
	if cursor != "" {
		params.Set("cursor", cursor)
	}
	data, err := shortDramaGet[shortDramaPage](ctx, c, params)
	for i := range data.Items {
		data.Items[i].Provider = firstNonempty(data.Items[i].Provider, provider)
	}
	return data, err
}

func (c *apiClient) shortDramaDetail(ctx context.Context, provider, id string) (shortDramaDetail, error) {
	data, err := shortDramaGet[shortDramaDetail](ctx, c, url.Values{
		"action": {"detail"}, "provider": {provider}, "id": {id},
	})
	if data.Provider == "" {
		data.Provider = provider
	}
	if data.ID == "" {
		data.ID = id
	}
	if err == nil && (data.ID != id || data.Provider != provider) {
		return shortDramaDetail{}, errors.New("短剧详情与请求不匹配")
	}
	if err == nil && provider == "dongpian" && ctx.Err() == nil {
		c.mu.Lock()
		if c.token != "" {
			c.shortIndex = nil
			if len(data.Episodes) > 0 && len(data.Episodes) <= 1000 {
				snapshot := data
				snapshot.Related = nil
				snapshot.Episodes = slices.Clone(data.Episodes)
				c.shortIndex = &shortDramaIndex{detail: snapshot, until: time.Now().Add(5 * time.Minute)}
			}
		}
		c.mu.Unlock()
	}
	return data, err
}

func (c *apiClient) shortDramaPlayback(ctx context.Context, provider, id, token string) (shortDramaPlayback, error) {
	return shortDramaGet[shortDramaPlayback](ctx, c, url.Values{
		"action": {"playback"}, "provider": {provider}, "id": {id}, "token": {token},
	})
}

func splitShortDramaID(id string) (provider, raw string) {
	if provider, raw, ok := strings.Cut(id, ":"); ok {
		return firstNonempty(provider, "dongpian"), raw
	}
	return "dongpian", id
}

func shortDramaProviderLabel(provider string) string {
	switch provider {
	case "hongguo":
		return "红果"
	case "fanqie":
		return "番茄"
	default:
		return "懂片帝"
	}
}

func shortDramaSourceName(provider string) string {
	return shortDramaProviderLabel(provider) + "短剧"
}

func (item shortDramaItem) result(fallbackProvider string) searchResult {
	provider := firstNonempty(item.Provider, fallbackProvider, "dongpian")
	meta := firstNonempty(item.Subtitle, item.Category)
	if meta == "" && item.EpisodeCount > 0 {
		meta = fmt.Sprintf("共 %d 集", item.EpisodeCount)
	}
	return searchResult{
		short:      true,
		Source:     shortDramaSource,
		SourceName: shortDramaSourceName(provider),
		ID:         provider + ":" + item.ID,
		Title:      item.Title,
		Poster:     item.Cover,
		Desc:       item.Description,
		Remarks:    meta,
		Episodes:   make([]string, max(0, item.EpisodeCount)),
	}
}

func (detail shortDramaDetail) result(provider, rawID string) searchResult {
	item := detail.shortDramaItem
	if item.ID == "" {
		item.ID = rawID
	}
	if item.Provider == "" {
		item.Provider = provider
	}
	out := item.result(provider)
	count := len(detail.Episodes)
	if count == 0 {
		count = detail.EpisodeCount
	}
	out.Episodes = make([]string, max(0, count))
	if len(detail.Episodes) > 0 {
		out.EpisodeTitles = make([]string, len(detail.Episodes))
		for i, episode := range detail.Episodes {
			number := episode.Number
			if number < 1 {
				number = i + 1
			}
			out.EpisodeTitles[i] = firstNonempty(episode.Title, fmt.Sprintf("第 %d 集", number))
		}
	}
	return out
}

func shortDramaAction(provider, mode, query string) string {
	if strings.TrimSpace(query) != "" {
		return "search"
	}
	if provider == "hongguo" && mode == "rank" {
		return "rank"
	}
	if provider == "dongpian" {
		return "filter"
	}
	return "feed"
}

func (c *apiClient) shortDramaDetailResult(ctx context.Context, id string) (searchResult, error) {
	provider, raw := splitShortDramaID(id)
	detail, err := c.shortDramaDetail(ctx, provider, raw)
	if err != nil {
		return searchResult{}, err
	}
	return detail.result(provider, raw), nil
}

func (c *apiClient) shortDramaEpisode(ctx context.Context, item searchResult, index int) (searchResult, error) {
	return c.resolveDramaEpisode(ctx, item, index, false)
}

// Reuse the episode list, not the resolved playback URL. Background preparation
// is allowed one playback lookup and must never trigger a series refresh.
func (c *apiClient) resolveDramaEpisode(ctx context.Context, item searchResult, index int, preload bool) (searchResult, error) {
	if err := ctx.Err(); err != nil {
		return searchResult{}, err
	}
	provider, raw := splitShortDramaID(item.ID)
	if provider != "dongpian" {
		return searchResult{}, errors.New("当前短剧源暂未开放播放")
	}
	if index < 0 || raw == "" {
		return searchResult{}, errors.New("该分集不存在")
	}
	cached := c.cachedDrama(provider, raw)
	if cached == nil || index >= len(cached.detail.Episodes) || cached.detail.Episodes[index].Token == "" {
		if preload {
			return searchResult{}, errors.New("没有可预缓冲的短剧分集")
		}
		detail, err := c.shortDramaDetail(ctx, provider, raw)
		if err != nil {
			return searchResult{}, err
		}
		return c.playDramaEpisode(ctx, detail, index)
	}
	previous := cached.detail.Episodes[index]
	out, err := c.playDramaEpisode(ctx, cached.detail, index)
	if err == nil || ctx.Err() != nil || isSessionFailure(err) || (previous.Playable != nil && !*previous.Playable) {
		return out, err
	}
	c.mu.Lock()
	if c.shortIndex == cached {
		c.shortIndex = nil
	}
	c.mu.Unlock()
	if preload {
		return out, err
	}
	// Retry once only if the refreshed list still names this episode
	// and the provider has actually issued a new playback token.
	fresh, refreshErr := c.shortDramaDetail(ctx, provider, raw)
	if refreshErr != nil || index >= len(fresh.Episodes) {
		return out, err
	}
	next := fresh.Episodes[index]
	if next.Token == previous.Token || next.Number != previous.Number || next.Title != previous.Title {
		return out, err
	}
	return c.playDramaEpisode(ctx, fresh, index)
}

func (c *apiClient) playDramaEpisode(ctx context.Context, detail shortDramaDetail, index int) (searchResult, error) {
	if index < 0 || index >= len(detail.Episodes) {
		return searchResult{}, errors.New("该分集不存在")
	}
	out := detail.result(detail.Provider, detail.ID)
	episode := detail.Episodes[index]
	if episode.Token == "" || (episode.Playable != nil && !*episode.Playable) {
		return out, errors.New("暂未获取到可播放分集，请稍后重试")
	}
	playback, err := c.shortDramaPlayback(ctx, detail.Provider, detail.ID, episode.Token)
	if err != nil {
		return out, err
	}
	if strings.TrimSpace(playback.URL) == "" {
		return out, errors.New("播放地址为空")
	}
	out.Episodes[index] = playback.URL
	out.short = true
	return out, nil
}

func shortDramaOptionRow(label string, options []shortDramaFilterOption, selected *ui.Signal[string]) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
		ui.Text(label).Style(mutedStyle, s.FontSize(12))
		ui.Row().Style(rowStyle, s.Overflow(s.ScrollX), s.Gap(6)).Children(func() {
			for _, option := range options {
				option := option
				active := func() bool { return selected.Get() == option.Value }
				ui.ButtonBase().Label(label+" "+option.Name).AccessSelected(active).
					Style(s.Shrink(0), s.Height(32), s.Radius(16), s.Padding(0, 12), s.Dynamic(func() s.Attr {
						if active() {
							return s.Background(s.Palette.Accent)
						}
						return s.Background(s.Palette.Surface)
					})).OnClick(func() { selected.Set(option.Value) }).Children(func() {
					ui.Text(option.Name).Style(s.FontSize(12), s.SingleLine(true), s.TextColor(func() s.Color {
						if active() {
							return videoInk
						}
						return s.Palette.Text
					}))
				})
			}
		})
	})
}

func dongpianAreas() []shortDramaFilterOption {
	return []shortDramaFilterOption{
		{Name: "全部", Value: ""},
		{Name: "中国大陆", Value: "中国大陆"},
		{Name: "中国香港", Value: "中国香港"},
		{Name: "中国台湾", Value: "中国台湾"},
		{Name: "美国", Value: "美国"},
		{Name: "韩国", Value: "韩国"},
		{Name: "日本", Value: "日本"},
		{Name: "英国", Value: "英国"},
		{Name: "泰国", Value: "泰国"},
	}
}

func dongpianYears() []shortDramaFilterOption {
	options := []shortDramaFilterOption{{Name: "全部", Value: ""}}
	year := time.Now().Year()
	for y := year; y >= 2020; y-- {
		value := strconv.Itoa(y)
		options = append(options, shortDramaFilterOption{Name: value, Value: value})
	}
	return options
}

func dongpianSorts() []shortDramaFilterOption {
	return []shortDramaFilterOption{
		{Name: "热播", Value: "trending"},
		{Name: "最热", Value: "heat_desc"},
		{Name: "最新更新", Value: "updated_desc"},
		{Name: "年份", Value: "year_desc"},
	}
}

func (a *app) shortDramaPage() {
	provider := ui.NewSignal("dongpian")
	mode := ui.NewSignal("feed")
	query := ui.NewSignal("")
	search := ui.NewSignal("")
	area := ui.NewSignal("")
	year := ui.NewSignal("")
	sort := ui.NewSignal("trending")
	providers := ui.NewSignalFunc(map[string]shortDramaProvider{
		"dongpian": {Available: true, Label: "懂片帝"},
		"hongguo":  {Available: true, Label: "红果"},
		"fanqie":   {Available: false, Label: "番茄"},
	}, nil)
	a.load(func(ctx context.Context, c *apiClient) func() {
		data, err := c.shortDramaStatus(ctx)
		return func() {
			if err == nil && len(data) > 0 {
				merged := providers.Peek()
				next := make(map[string]shortDramaProvider, len(merged)+len(data))
				for key, value := range merged {
					next[key] = value
				}
				for key, value := range data {
					next[key] = value
				}
				providers.Set(next)
			}
		}
	})
	content := func(scroll *ui.ScrollState) {
		ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(12)).Children(func() {
			ui.Text("短剧").Role(ui.RoleHeading).Level(1).Style(titleStyle, s.FontSize(24))
			ui.Dynamic(func() {
				state := providers.Get()
				ui.Row().Style(rowStyle, s.Overflow(s.ScrollX), s.Gap(6)).Children(func() {
					for _, id := range []string{"dongpian", "hongguo", "fanqie"} {
						info := state[id]
						if info.Label == "" {
							info.Label = shortDramaProviderLabel(id)
						}
						label := info.Label
						if !info.Available {
							label += "（未配置）"
						}
						active := func() bool { return provider.Get() == id }
						ui.ButtonBase().Label(label).AccessSelected(active).
							Style(s.Shrink(0), s.Height(34), s.Radius(17), s.Padding(0, 12), s.Dynamic(func() s.Attr {
								if active() {
									return s.Background(s.Palette.Accent)
								}
								return s.Background(s.Palette.Surface)
							})).Disabled(!info.Available).OnClick(func() {
							provider.Set(id)
							mode.Set("feed")
							query.Set("")
							search.Set("")
							area.Set("")
							year.Set("")
							sort.Set("trending")
						}).Children(func() {
							ui.Text(label).Style(s.FontSize(13), s.SingleLine(true), s.TextColor(func() s.Color {
								if active() {
									return videoInk
								}
								return s.Palette.Text
							}))
						})
					}
				})
			})
			submit := func() {
				mode.Set("feed")
				query.Set(strings.TrimSpace(search.Peek()))
			}
			ui.Row().Style(rowStyle, s.Gap(6)).Children(func() {
				ui.TextInput(search).Placeholder("搜索短剧").Autocorrect(false).
					Keyboard(ui.KeyboardSearch).ReturnKey(ui.ReturnSearch).Search().OnSubmit(submit).
					Label("搜索短剧").Style(equalCellStyle, s.MinHeight(42))
				ui.PrimaryButton("搜索").Style(touchStyle).OnClick(submit)
				ui.Show(func() bool { return search.Get() != "" || query.Get() != "" }, func() {
					ui.Button("清除").Style(touchStyle).OnClick(func() {
						search.Set("")
						query.Set("")
						mode.Set("feed")
					})
				})
			})
			ui.Dynamic(func() {
				ui.Row().Style(rowStyle, s.Gap(6)).Children(func() {
					for _, view := range []struct{ id, label string }{{"feed", "推荐"}, {"rank", "榜单"}} {
						active := func() bool { return mode.Get() == view.id && query.Get() == "" }
						ui.ButtonBase().Label("短剧"+view.label).AccessSelected(active).
							Style(s.Height(32), s.Radius(16), s.Padding(0, 12), s.Dynamic(func() s.Attr {
								if active() {
									return s.Background(s.Palette.Accent)
								}
								return s.Background(s.Palette.Surface)
							})).Disabled(view.id == "rank" && provider.Get() != "hongguo").OnClick(func() {
							mode.Set(view.id)
							query.Set("")
							search.Set("")
						}).Children(func() {
							ui.Text(view.label).Style(s.FontSize(13), s.TextColor(func() s.Color {
								if active() {
									return videoInk
								}
								return s.Palette.Text
							}))
						})
					}
				})
			})
			ui.Dynamic(func() {
				if provider.Get() != "dongpian" || mode.Get() != "feed" || query.Get() != "" {
					return
				}
				shortDramaOptionRow("地区", dongpianAreas(), area)
				shortDramaOptionRow("年份", dongpianYears(), year)
				shortDramaOptionRow("排序", dongpianSorts(), sort)
			})
			ui.Dynamic(func() {
				p, m, q := provider.Get(), mode.Get(), query.Get()
				a.shortDramaFeed(scroll, shortDramaAction(p, m, q), p, q, area.Get(), year.Get(), sort.Get())
			})
		})
	}
	if runtime.GOOS == "windows" {
		a.browseShell("短剧", content)
		return
	}
	a.mobileBrowseShell("短剧", func() {
		scroll := ui.NewScrollState()
		ui.ScrollView().TrackScroll(scroll).Style(scrollBodyStyle).Children(func() { content(scroll) })
	})
}

func (a *app) shortDramaFeed(scroll *ui.ScrollState, action, provider, query, area, year, sort string) {
	items := ui.NewSignalFunc([]shortDramaItem(nil), nil)
	loading := ui.NewSignal(false)
	failed := ui.NewSignal(false)
	hasMore := ui.NewSignal(false)
	cursor := ui.NewSignal("")
	status := ui.NewSignal("")
	requestID := 0
	load := func(reset bool) {
		if loading.Peek() || (!reset && !hasMore.Peek()) {
			return
		}
		requestID++
		id := requestID
		if reset {
			items.Set(nil)
			hasMore.Set(false)
			cursor.Set("")
		}
		loading.Set(true)
		failed.Set(false)
		status.Set("")
		nextCursor := ""
		if !reset {
			nextCursor = cursor.Peek()
		}
		a.load(func(ctx context.Context, c *apiClient) func() {
			page, err := c.shortDramaPage(ctx, action, provider, query, area, year, sort, nextCursor)
			return func() {
				if id != requestID {
					return
				}
				loading.Set(false)
				if err != nil {
					failed.Set(true)
					status.Set(humanError(err))
					return
				}
				seen := map[string]bool{}
				next := items.Peek()
				if reset {
					next = nil
				} else {
					for _, item := range next {
						seen[firstNonempty(item.Provider, provider)+"-"+item.ID] = true
					}
				}
				for _, item := range page.Items {
					item.Provider = firstNonempty(item.Provider, provider)
					key := item.Provider + "-" + item.ID
					if item.ID == "" || seen[key] {
						continue
					}
					seen[key] = true
					next = append(next, item)
				}
				items.Set(next)
				hasMore.Set(page.HasMore)
				nextPage := firstNonempty(page.Cursor)
				if nextPage == "" && page.NextOffset > 0 {
					nextPage = strconv.Itoa(page.NextOffset)
				}
				cursor.Set(nextPage)
				if len(next) == 0 {
					status.Set("暂无短剧内容")
				}
			}
		})
	}
	load(true)
	ui.Dynamic(func() {
		list := items.Get()
		if len(list) > 0 {
			for row := range slices.Chunk(list, 3) {
				mobileGrid(row, 12, func(item shortDramaItem) { a.shortCard(item.result(provider)) })
			}
		}
		if failed.Get() {
			ui.Text(status.Get()).Style(dangerStyle)
		} else if loading.Get() && len(list) == 0 {
			ui.Row().Style(rowStyle, s.Justify(s.Center), s.Padding(16)).Children(func() {
				ui.Text("正在加载短剧…").Style(mutedStyle)
			})
		} else if len(list) == 0 && status.Get() != "" {
			ui.Text(status.Get()).Style(mutedStyle, s.Padding(16), s.AlignSelf(s.Center))
		}
	})
	ui.Dynamic(func() {
		if loading.Get() && len(items.Get()) > 0 {
			ui.Text("正在加载更多…").Style(mutedStyle, s.AlignSelf(s.Center))
		}
		ui.Show(func() bool { return !loading.Get() && (failed.Get() || hasMore.Get()) }, func() {
			ui.Button(func() string {
				if failed.Get() {
					return "重试"
				}
				return "加载更多"
			}).Style(touchStyle, s.AlignSelf(s.Center)).OnClick(func() {
				load(failed.Peek() && len(items.Peek()) == 0)
			})
		})
	})
	_ = scroll
}

func (a *app) shortDramaDetailPage(id string, active func() bool) {
	provider, raw := splitShortDramaID(id)
	reload := ui.NewSignal(0)
	ui.Dynamic(func() {
		reload.Get()
		detail := ui.NewSignal[*shortDramaDetail](nil)
		problem := ui.NewSignal[error](nil)
		a.load(func(ctx context.Context, c *apiClient) func() {
			data, err := c.shortDramaDetail(ctx, provider, raw)
			return func() {
				if err != nil {
					problem.Set(err)
					return
				}
				detail.Set(&data)
			}
		})
		ui.Dynamic(func() {
			data, err := detail.Get(), problem.Get()
			switch {
			case err != nil:
				ui.Column().Style(pageStyle).Children(func() {
					ui.Text(humanError(err)).Style(dangerStyle)
					ui.Button("重试").Style(touchStyle).OnClick(func() { reload.Set(reload.Peek() + 1) })
				})
			case data == nil:
				ui.Text("正在加载短剧详情…").Style(mutedStyle, s.Padding(16))
			default:
				a.shortDramaDetailBody(provider, raw, data, active)
			}
		})
	})
}

func (a *app) shortDramaDetailBody(provider, raw string, detail *shortDramaDetail, active func() bool) {
	item := detail.result(provider, raw)
	resume := a.detailProgress(&item, active)
	v := a.phoneEpisodes(&item, -1, false)
	ui.ScrollView().Style(scrollBodyStyle).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(12), s.Gap(12)).Children(func() {
			ui.Row().Style(rowStyle, s.Align(s.Start), s.Gap(12)).Children(func() {
				ui.Box().Style(s.Width(108), s.Height(156), s.Radius(10), s.Background(s.Palette.Border), s.Shrink(0)).Children(func() {
					if isAllowedPlaybackURL(item.Poster) {
						netimage.Image(item.Poster, netimage.Options{MaxSide: 480}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(10))
					}
				})
				ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(6)).Children(func() {
					ui.Text(item.Title).Role(ui.RoleHeading).Level(1).Style(titleStyle, s.FontSize(21))
					ui.Text(item.SourceName).Style(mutedStyle, s.FontSize(13))
					meta := firstNonempty(detail.Subtitle, detail.Category)
					if detail.EpisodeCount > 0 || len(detail.Episodes) > 0 {
						count := len(detail.Episodes)
						if count == 0 {
							count = detail.EpisodeCount
						}
						meta = strings.TrimSpace(meta + fmt.Sprintf(" · 共 %d 集", count))
					}
					if meta != "" {
						ui.Text(meta).Style(mutedStyle, s.FontSize(13))
					}
				})
			})
			ui.Row().Style(rowStyle, s.Wrap(true), s.Gap(8)).Children(func() {
				a.phonePlayAction(&item, v, resume)
				a.favoriteButton(&item)
			})
			progressCaption(resume)
			if desc := plainDescription(firstNonempty(detail.Description, item.Desc)); desc != "" {
				ui.Column().Style(sectionStyle).Children(func() {
					ui.Text("简介").Style(titleStyle)
					ui.Text(desc)
				})
			}
			if len(item.Episodes) > 0 {
				ui.Text(fmt.Sprintf("选集 · 共 %d 集", len(item.Episodes))).Style(titleStyle)
				a.detailEpisodeGrid(&item, v, resume)
			}
			if len(detail.Related) > 0 {
				ui.Text("相关推荐").Style(titleStyle)
				mediaGrid(detail.Related[:min(12, len(detail.Related))], func(related shortDramaItem) {
					a.shortCard(related.result(provider))
				})
			}
		})
	})
}

func (a *app) shortDramaHotShelf() {
	items := ui.NewSignalFunc([]shortDramaItem(nil), nil)
	a.load(func(ctx context.Context, c *apiClient) func() {
		page, err := c.shortDramaPage(ctx, "feed", "dongpian", "", "", "", "", "")
		return func() {
			if err == nil {
				items.Set(page.Items)
			}
		}
	})
	ui.Dynamic(func() {
		list := items.Get()
		if len(list) == 0 {
			return
		}
		ui.Text("更多短剧").Style(titleStyle)
		mediaGrid(list[:min(12, len(list))], func(item shortDramaItem) {
			a.shortCard(item.result("dongpian"))
		})
	})
}

func (a *app) shortDramaSearchSection(query string) {
	query = strings.TrimSpace(query)
	if query == "" {
		return
	}
	items := ui.NewSignalFunc([]shortDramaItem(nil), nil)
	a.load(func(ctx context.Context, client *apiClient) func() {
		page, err := client.shortDramaPage(ctx, "search", "dongpian", query, "", "", "", "")
		return func() {
			if err == nil {
				items.Set(page.Items)
			}
		}
	})
	ui.Dynamic(func() {
		list := items.Get()
		if len(list) == 0 {
			return
		}
		ui.Row().Style(rowStyle, s.Justify(s.SpaceBetween)).Children(func() {
			ui.Text("短剧").Role(ui.RoleHeading).Level(2).Style(titleStyle, s.FontSize(18))
			ui.Row().Style(rowStyle, s.Grow(0), s.Gap(8)).Children(func() {
				ui.Text("懂片帝").Style(mutedStyle, s.FontSize(12))
				ui.Button("更多短剧").Style(touchStyle).OnClick(func() { a.router.Push("/short-drama") })
			})
		})
		mediaGrid(list[:min(6, len(list))], func(item shortDramaItem) {
			a.shortCard(item.result("dongpian"))
		})
	})
}
