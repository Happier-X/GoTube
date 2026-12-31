package main

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"
)

// Keep the IDs and the JSON representation compatible with the web layout.
type homeModule struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Order   int    `json:"order"`
}

type homeSection struct {
	id, title, more string
}

var androidHomeSections = []homeSection{
	{"hotTvShows", "电视剧热播", "/browse/tv"},
	{"hotMovies", "电影热播", "/browse/movie"},
	{"hotVarietyShows", "综艺热播", "/browse/show"},
	{"hotAnime", "动漫热播", "/browse/anime"},
	{"hotDocumentary", "纪录片热播", "/browse/doc"},
	{"hotDuanju", "短剧热播", "/short-drama"},
}

func normalizeHomeModules(saved []homeModule) []homeModule {
	order := slices.Clone(saved)
	slices.SortStableFunc(order, func(a, b homeModule) int { return cmp.Compare(a.Order, b.Order) })
	remaining := make(map[string]homeSection, len(androidHomeSections))
	for _, section := range androidHomeSections {
		remaining[section.id] = section
	}
	modules := make([]homeModule, 0, len(androidHomeSections))
	for _, module := range order {
		if section, ok := remaining[module.ID]; ok {
			modules = append(modules, homeModule{section.id, section.title, module.Enabled, len(modules)})
			delete(remaining, module.ID)
		}
	}
	for _, section := range androidHomeSections {
		if _, ok := remaining[section.id]; ok {
			modules = append(modules, homeModule{section.id, section.title, true, len(modules)})
		}
	}
	return modules
}

func decodeHomeModules(raw string) ([]homeModule, bool) {
	var modules []homeModule
	if json.Unmarshal([]byte(raw), &modules) != nil || modules == nil {
		return nil, false
	}
	return normalizeHomeModules(modules), true
}

func visibleHomeSections(modules []homeModule) []homeSection {
	var sections []homeSection
	for _, module := range modules {
		if module.Enabled {
			for _, section := range androidHomeSections {
				if section.id == module.ID {
					sections = append(sections, section)
					break
				}
			}
		}
	}
	return sections
}

type androidHomeConfig struct {
	TVModeEnabled                                                                                    bool
	Version, HomeBackgroundImage, RateBadgeStyle, LoadingStyle                                       string
	AIDefaultMessageNoVideo, AIDefaultMessageWithVideo                                               string
	DanmakuAutoLoadDefault                                                                           *bool
	TvboxSubscribeEnabled                                                                            bool
	externalRoomPending                                                                              bool
	RecommendationDataSource                                                                         string
	AIEnableComments                                                                                 bool
	EnableComments                                                                                   bool
	SiteName, TMDBImageBaseURL                                                                       string
	CanWatchLive, AdvancedRecommendationEnabled                                                      bool
	EnableSourceSearch                                                                               *bool
	CanWatchWebLive, AIEnabled, AIEnableHomepageEntry, AIEnableVideoCardEntry, AIEnablePlayPageEntry bool
	AnnouncementDisplayMode, Announcement, StorageType, ManageUsersRole                              string
	EnableOfflineDownload, CanManageOfflineDownload                                                  bool
	WatchRoom                                                                                        struct {
		Enabled                       bool
		ServerType, ExternalServerURL string
	}
}

type homeFeedCache struct {
	entries []homeHotEntry
	saved   time.Time
}

type homeHotEntry struct {
	kind  string
	rec   recommendation
	short searchResult
}

func (a *app) homeHotCard(entry homeHotEntry) {
	if entry.kind == "duanju" {
		a.shortCard(entry.short)
		return
	}
	a.recommendationCard(entry.rec)
}

func mergeHomeBuckets(buckets [][]homeHotEntry) []homeHotEntry {
	seen := map[string]bool{}
	var merged []homeHotEntry
	maxLen := 0
	for _, bucket := range buckets {
		if len(bucket) > maxLen {
			maxLen = len(bucket)
		}
	}
	for index := 0; index < maxLen; index++ {
		for _, bucket := range buckets {
			if index >= len(bucket) {
				continue
			}
			entry := bucket[index]
			key := entry.kind + "|" + entry.rec.Title + "|" + entry.rec.Year + "|" + entry.short.Title + "|" + entry.short.Year
			if seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, entry)
		}
	}
	return merged
}

func (a *app) homeHotSectionFetch(ctx context.Context, client *apiClient, section homeSection) ([]homeHotEntry, error) {
	if section.id == "hotDuanju" {
		page, err := requestJSON[struct{ Data []searchResult }](ctx, client, "/api/duanju/recommends")
		if err != nil {
			return nil, err
		}
		items := page.Data[:min(12, len(page.Data))]
		out := make([]homeHotEntry, 0, len(items))
		for _, item := range items {
			if item.Source == "" || item.Source == shortDramaSource || item.ID == "" {
				continue
			}
			item.short = true
			out = append(out, homeHotEntry{kind: "duanju", short: item})
		}
		return out, nil
	}
	kind, category, region := "tv", "tv", "tv"
	switch section.id {
	case "hotMovies":
		kind, category, region = "movie", "热门", "全部"
	case "hotVarietyShows":
		category, region = "show", "show"
	case "hotAnime":
		region = "tv_animation"
	case "hotDocumentary":
		region = "tv_documentary"
	}
	items, err := client.doubanRecommendations(ctx, kind, category, region, 0)
	if err != nil {
		return nil, err
	}
	items = items[:min(12, len(items))]
	out := make([]homeHotEntry, 0, len(items))
	for _, item := range items {
		out = append(out, homeHotEntry{kind: section.id, rec: item})
	}
	return out, nil
}

// Show the first results immediately. Coalesce nearby replies so six feeds
// don't repeatedly unmount the same visible posters and their image watchers.
func homeWallUpdates(buckets [][]homeHotEntry, hot *ui.Signal[[]homeHotEntry]) func(int, []homeHotEntry) {
	view := ui.Current()
	var cancel func()
	ui.OnCleanup(func() {
		if cancel != nil {
			cancel()
		}
	})
	return func(i int, entries []homeHotEntry) {
		if reflect.DeepEqual(buckets[i], entries) {
			return
		}
		buckets[i] = entries
		if len(hot.Peek()) == 0 {
			hot.Set(mergeHomeBuckets(buckets))
		} else if cancel == nil {
			cancel = view.After(80*time.Millisecond, func() {
				cancel = nil
				hot.Set(mergeHomeBuckets(buckets))
			})
		}
	}
}

func (a *app) homeHotWall(mobile bool) {
	a.localHome()
	sections := androidHomeSections
	if !mobile && a.homeModules != nil {
		sections = visibleHomeSections(a.homeModules.Peek())
	}
	buckets := make([][]homeHotEntry, len(sections))
	pending := len(sections)
	var problem error
	fresh := make([]bool, len(sections))
	for i, section := range sections {
		cached := a.api.homeFeeds[section.id]
		buckets[i] = cached.entries
		if len(cached.entries) > 0 && time.Since(cached.saved) < 10*time.Minute {
			fresh[i] = true
			pending--
		}
	}
	hot := ui.NewSignalFunc(mergeHomeBuckets(buckets), nil)
	update := homeWallUpdates(buckets, hot)
	initial := "正在加载热播内容…"
	if pending == 0 {
		initial = "暂无热播内容，请稍后再试"
	}
	status := ui.NewSignal(initial)
	ui.Column().Style(s.Width(s.Fill), s.Padding(12, 8), s.Gap(16)).Children(func() {
		ui.Text("热播推荐").Role(ui.RoleHeading).Level(2).Style(titleStyle, s.FontSize(22))
		ui.Dynamic(func() {
			list := hot.Get()
			if len(list) == 0 {
				ui.Row().Style(rowStyle, s.Justify(s.Center), s.Padding(24)).Children(func() {
					ui.Text(status).Style(mutedStyle)
				})
				return
			}
			if mobile {
				posterGrid(list, 8, a.homeHotCard)
			} else {
				mediaGrid(list, a.homeHotCard)
			}
		})
	})
	for i, section := range sections {
		if fresh[i] {
			continue
		}
		a.load(func(ctx context.Context, client *apiClient) func() {
			entries, err := a.homeHotSectionFetch(ctx, client, section)
			return func() {
				pending--
				if err != nil {
					problem = err
				}
				if len(entries) > 0 {
					if client.homeFeeds == nil {
						client.homeFeeds = make(map[string]homeFeedCache)
					}
					client.homeFeeds[section.id] = homeFeedCache{entries, time.Now()}
					client.savePhoneCache()
					update(i, entries)
				}
				if pending == 0 && len(hot.Peek()) == 0 {
					if problem != nil {
						status.Set("热播内容加载失败 · " + humanError(problem))
					} else {
						status.Set("暂无热播内容，请稍后再试")
					}
				}
			}
		})
	}

}

func (a *app) androidHomePage() {
	a.mobileBrowseShell("首页", func() {
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			a.mobileHero()
			a.homeHotWall(true)
		})
	})
}
func homeAction(label, path string, click func()) {
	size := ui.Current().Size()
	ui.ButtonBase().Label(label).Style(s.Height(36), s.Radius(18), s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Dynamic(func() s.Attr {
		if size.Get().Width < 360 {
			return s.Padding(0, 5)
		}
		return s.Padding(0, 14)
	})).OnClick(click).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6), s.Height(s.Fill)).Children(func() {
			ui.Icon(playbackIcon(path)).Style(s.Width(16), s.Height(16), mutedStyle)
			ui.Text(label).Style(s.FontSize(14), s.SingleLine(true))
		})
	})
}

func (a *app) homeHeading(title, more string) {
	ui.Row().Style(rowStyle, s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(title).Role(ui.RoleHeading).Level(2).Style(titleStyle, s.FontSize(18), s.Grow(1), s.MinWidth(0))
		if more != "" {
			ui.ButtonBase().Label("查看更多"+title).Style(s.MinHeight(44), s.Justify(s.Center), s.Padding(0, 10)).OnClick(func() { a.router.Push(more) }).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(4)).Children(func() {
					ui.Text("查看更多").Style(mutedStyle, s.FontSize(14))
					ui.Icon(playbackIcon("M9 6l6 6-6 6")).Style(s.Width(16), s.Height(16), mutedStyle)
				})
			})
		}
	})
}

func homeShelf[T any](label string, width int, items []T, render func(T)) {
	ui.Row().Role(ui.RoleScroll).Label(label).Style(rowStyle, s.Gap(8), s.Align(s.Start), s.Overflow(s.ScrollX)).Children(func() {
		for _, item := range items {
			ui.Column().Style(s.Width(width), s.Shrink(0), s.Gap(4)).Children(func() { render(item) })
		}
	})
}

func (a *app) androidHomeSection(section homeSection, tmdbBase func() string) {
	switch section.id {
	case "hotDuanju":
		homeOptional(a, "/api/duanju/recommends", func(items []searchResult) {
			items = items[:min(20, len(items))]
			a.homeHeading(section.title, section.more)
			homeShelf(section.title, 96, items, a.shortCard)
		})
	case "upcomingContent":
		homeOptional(a, "/api/tmdb/upcoming", func(items []upcomingTitle) {
			items = slices.Clone(items)
			slices.SortStableFunc(items, func(a, b upcomingTitle) int {
				return strings.Compare(firstNonempty(a.Date, "9999"), firstNonempty(b.Date, "9999"))
			})
			items = items[:min(20, len(items))]
			a.homeHeading(section.title, section.more)
			homeShelf(section.title, 96, items, func(item upcomingTitle) {
				poster := ""
				if strings.HasPrefix(item.Poster, "/") {
					poster = strings.TrimRight(firstNonempty(tmdbBase(), "https://image.tmdb.org"), "/") + "/t/p/w342" + item.Poster
				}
				a.upcomingCard(item, poster)
			})
		})
	default:
		kind := strings.TrimPrefix(section.more, "/browse/")
		a.homeHeading(section.title, section.more)
		reload := ui.NewSignal(0)
		ui.Dynamic(func() {
			reload.Get()
			listPage(a, func(ctx context.Context, client *apiClient) ([]recommendation, error) {
				return client.recommendations(ctx, kind)
			}, func() { reload.Set(reload.Peek() + 1) }, func(items []recommendation) {
				items = items[:min(20, len(items))]
				homeShelf(section.title, 96, items, func(item recommendation) {
					a.recommendationCard(item)
				})
			})
		})
	}
}

func homeRating(date string, rating float64) string {
	if rating <= 0 {
		return date
	}
	return strings.TrimSpace(date + fmt.Sprintf("  ★ %.1f", rating))
}

func (a *app) searchFromHome(title string) {
	a.query.Set(title)
	a.router.Push("/search")
	a.searchNow()
}

func homeCard(title, meta, poster string, ratio float64, open func(), hold ...func()) {
	phoneBadges{}.card(title, meta, poster, ratio, -1, open, hold...)
}

type phoneBadges struct {
	source, rating, style, year string
	episodes, current           int
}

func (b phoneBadges) draw() {
	// Keep both badges inside the cover, with a separate line for the subtitle.
	top := ""
	color := s.RGBA(0, 0, 0, .72)
	if b.rating != "" && b.rating != "0" && b.rating != "暂无评分" {
		top = "★ " + b.rating
		color = s.Hex("#be185d")
		if b.style == "flag" || b.style == "medal" {
			phoneRating(b.rating, b.style)
			top = ""
		}
	} else if b.episodes > 1 {
		top = fmt.Sprintf("共%d集", b.episodes)
		if b.current > 0 {
			top = fmt.Sprintf("%d/%d", b.current, b.episodes)
		}
	}
	year := ""
	yearY := 26
	if b.rating != "" && (b.style == "medal" || b.style == "flag") {
		yearY = 44
	}
	if b.episodes > 1 && b.year != "" && b.year != "unknown" {
		digits := strings.Map(func(r rune) rune {
			if r >= '0' && r <= '9' {
				return r
			}
			return -1
		}, b.year)
		if digits != "" {
			digits = "0" + digits
			year = digits[len(digits)-2:] + "年"
		}
	}
	for _, badge := range []struct {
		label string
		edge  s.Attr
		bg    s.Color
	}{
		{top, s.Top(4), color}, {year, s.Top(yearY), s.RGBA(0, 0, 0, .72)}, {b.source, s.Bottom(4), s.RGBA(0, 0, 0, .72)},
	} {
		if badge.label == "" {
			continue
		}
		ui.Row().PassThrough(true).Style(s.Position(s.Absolute), badge.edge, s.Right(4), s.Left(4), s.Justify(s.End)).Children(func() {
			ui.Text(badge.label).PassThrough(true).Style(s.MaxWidth(s.Fill), s.SingleLine(true), s.Radius(7), s.Padding(3, 5), s.FontSize(10), s.FontWeight(s.Bold), s.TextColor(videoInk), s.Background(badge.bg))
		})
	}
}

func (b phoneBadges) card(title, meta, poster string, ratio, progress float64, open func(), hold ...func()) {
	b.cardContent(title, meta, poster, ratio, progress, open, nil, hold...)
}
func (b phoneBadges) cardContent(title, meta, poster string, ratio, progress float64, open, art func(), hold ...func()) {
	label := strings.TrimSpace(title + " " + meta)
	if b.source != "" {
		label = strings.Join(compactPlaybackMeta(label, b.source), " · ")
	}
	button := ui.ButtonBase().Label(label).Style(s.Width(s.Fill), s.Radius(12)).OnClick(open)
	if len(hold) > 0 {
		button.OnLongPress(hold[0])
	}
	button.Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			cover := ui.Box().Style(s.Width(s.Fill), s.AspectRatio(ratio), s.Radius(12), s.Overflow(s.Clip), s.Background(s.Palette.Border))
			near := cover.InView(ui.InViewOptions{Margin: s.Pad(240)})
			cover.Children(func() {
				ui.Show(near.Get, func() {
					if art != nil {
						art()
					} else if isAllowedPlaybackURL(poster) {
						netimage.Image(poster, netimage.Options{MaxSide: 360, NoFade: true}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(12))
					}
				})
				b.draw()
			})
			if progress >= 0 {
				ui.ProgressBar(progress).Label("观看进度").Style(s.Width(s.Fill), s.Height(4))
			}
			ui.Text(title).Style(s.Width(s.Fill), s.FontSize(14), s.TextAlign(s.Center), s.SingleLine(true))
			if meta != "" {
				ui.Text(meta).Style(s.Width(s.Fill), s.TextAlign(s.Center), mutedStyle, s.FontSize(12), s.SingleLine(true))
			}
		})
	})
}

func (a *app) siteAnnouncement() {
	open := ui.NewSignal(false)
	var message, key string
	ui.Watch(a.mobileConfig.Get, func(c, _ androidHomeConfig) {
		if c.Announcement == "" {
			return
		}
		message = plainDescription(c.Announcement)
		key = fmt.Sprintf("%x", sha256.Sum256([]byte(a.api.base+"\x00"+c.Announcement)))
		if message != "" && (c.AnnouncementDisplayMode == "every" || a.store.loadSettings().AnnouncementDigest != key) {
			open.Set(true)
		}
	})
	ui.Dialog(open, func(panel ui.Element) {
		panel.Style(s.Width(s.Percent(90)), s.MaxHeight(s.Percent(75)), s.Gap(12), s.Padding(16)).Children(func() {
			ui.Text("站点公告").Style(titleStyle)
			ui.ScrollView().Style(s.Width(s.Fill), s.MinHeight(0), s.Shrink(1)).Children(func() { ui.Text(message) })
			ui.Button("我知道了").Style(primaryStyle).OnClick(func() {
				p := a.store.loadSettings()
				p.AnnouncementDigest = key
				_ = a.store.saveSettings(p)
				open.Set(false)
			})
		})
	})
}
func (a *app) discoveryCard(title, meta, poster string) {
	a.ratedCard(title, meta, poster, "")
}
func (a *app) ratedCard(title, meta, poster, rating string) {
	open := func() { a.searchFromHome(title) }
	ui.Dynamic(func() {
		phoneBadges{rating: strings.TrimPrefix(rating, "★ "), style: a.mobileConfig.Get().RateBadgeStyle}.card(title, meta, poster, 2.0/3, -1, open, a.holdCard(searchResult{Title: title, Poster: poster, Remarks: strings.TrimSpace(meta + " " + rating)}, false, open))
	})
}
