package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"
)

type homeBanner struct {
	title, year, backdrop, poster, doubanID, overview, meta string
}

type trendingResponse struct {
	Source string
	List   []struct {
		ID              json.RawMessage
		Title, Overview string
		Backdrop        string  `json:"backdrop_path"`
		Poster          string  `json:"poster_path"`
		Date            string  `json:"release_date"`
		Rate            float64 `json:"vote_average"`
		Genres          []string
	}
}

func (feed trendingResponse) banners(base string) []homeBanner {
	imageURL := func(path, size string) string {
		if strings.HasPrefix(path, "/") {
			return strings.TrimRight(firstNonempty(base, "https://image.tmdb.org"), "/") + "/t/p/" + size + path
		}
		return path
	}
	var out []homeBanner
	for _, item := range feed.List {
		cover := imageURL(item.Backdrop, "w1280")
		if item.Title == "" || !isAllowedPlaybackURL(cover) || (item.Backdrop == item.Poster && feed.Source != "TX") {
			continue
		}
		b := homeBanner{title: item.Title, backdrop: cover, poster: imageURL(item.Poster, "w342"), overview: item.Overview, year: strings.Split(item.Date, "-")[0]}
		if feed.Source == "Douban" && string(item.ID) != "null" {
			b.doubanID = strings.Trim(string(item.ID), "\"")
		}
		var parts []string
		if item.Rate > 0 {
			parts = append(parts, fmt.Sprintf("★ %.1f", item.Rate))
		}
		if b.year != "" {
			parts = append(parts, b.year)
		}
		parts = append(parts, item.Genres[:min(2, len(item.Genres))]...)
		b.meta = strings.Join(parts, "   ·   ")
		out = append(out, b)
	}
	return out
}

func (a *app) mobileHero() {
	banners := ui.NewSignalFunc(a.api.homeBanners, nil)
	ui.Dynamic(func() {
		items := banners.Get()
		if len(items) == 0 {
			return
		}
		a.bannerCarousel(items)
	})
	if len(a.api.homeBanners) > 0 && time.Since(a.api.bannerTime) < time.Hour {
		return
	}
	base := a.mobileConfig.Peek().TMDBImageBaseURL
	a.load(func(ctx context.Context, client *apiClient) func() {
		result, err := requestJSON[trendingResponse](ctx, client, "/api/tmdb/trending")
		items := result.banners(base)
		return func() {
			if err == nil && len(items) > 0 {
				client.homeBanners = items
				client.bannerTime = time.Now()
				client.savePhoneCache()
				banners.Set(items)
			}
		}
	})
}

const bannerMaxSide = 1280

// Start only one image after the initial posters have had a head start.
// Keep the current title and action together until the next bitmap is ready.
func rotateBanner(items []homeBanner, slide *ui.Signal[int], visible ui.Reader[bool], load func(string) ui.Reader[ui.ImageSource]) {
	if len(items) < 2 {
		return
	}
	view := ui.Current()
	ui.Watch(visible.Get, func(on, _ bool) {
		if !on {
			return
		}
		i := slide.Peek()
		candidate := ui.NewSignal(-1)
		due := ui.NewSignal(false)
		ui.OnCleanup(view.After(5*time.Second, func() { candidate.Set((i + 1) % len(items)) }))
		ui.OnCleanup(view.After(8*time.Second, func() { due.Set(true) }))
		ui.Watch(candidate.Get, func(next, _ int) {
			if next < 0 {
				return
			}
			var image ui.Reader[ui.ImageSource]
			if url := items[next].backdrop; url != "" {
				image = load(url)
			}
			// Skip a stalled image without blocking the carousel indefinitely.
			if len(items) > 2 {
				ui.OnCleanup(view.After(8*time.Second, func() {
					after := (next + 1) % len(items)
					if after == i {
						after = (after + 1) % len(items)
					}
					candidate.Set(after)
				}))
			}
			ui.Watch(func() bool { return due.Get() && (image == nil || image.Get() != nil) }, func(ready, _ bool) {
				if ready {
					slide.Set(next)
				}
			})
		})
	})
}

func (a *app) bannerCarousel(items []homeBanner) {
	slide := ui.NewSignal(0)
	view := ui.Current()
	ui.Dynamic(func() {
		i := slide.Get()
		b := items[i]
		open := func() {
			if b.doubanID != "" {
				a.openCatalogCard(b.doubanID, doubanInfo{Title: b.title, Year: b.year, CoverURL: firstNonempty(b.poster, b.backdrop), Intro: b.overview, Subtitle: b.meta})
				return
			}
			a.featured = b
			a.router.Push("/featured")
		}
		hero := ui.Box().Label("首页轮播").Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return s.Height(min(356, max(228, view.Size().Get().Width*0.66))) }), s.Shrink(0), s.Overflow(s.Clip), s.Background(s.Palette.Surface))
		rotateBanner(items, slide, hero.InView(ui.InViewOptions{}), func(url string) ui.Reader[ui.ImageSource] {
			return netimage.Load(url, netimage.Options{MaxSide: bannerMaxSide})
		})
		hero.Children(func() {
			if b.backdrop != "" {
				netimage.Image(b.backdrop, netimage.Options{MaxSide: bannerMaxSide, NoFade: true}).Style(s.Width(s.Fill), s.Height(s.Fill))
			}
			ui.Column().Style(
				s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(s.Fill), s.Height(s.Fill),
				s.Justify(s.End), s.Padding(16), s.Gap(8),
				ui.GradientFill(ui.LinearGradient{From: s.RGBA(10, 11, 14, 0), To: s.RGBA(10, 11, 14, 1), Angle: 180}),
			).Children(func() {
				ui.Text(b.title).Role(ui.RoleHeading).Level(1).Style(s.FontSize(24), s.FontWeight(s.Bold), s.TextColor(s.Hex("#ffffff")), s.Width(s.Fill), s.SingleLine(true))
				if b.meta != "" {
					ui.Text(b.meta).Style(s.FontSize(13), s.SingleLine(true), s.TextColor(s.Hex("#e2e5eb")))
				}
				ui.ButtonBase().Label("查看详情").OnClick(open).Style(s.AlignSelf(s.Start), s.Height(38), s.Padding(0, 16), s.Justify(s.Center), s.Radius(9), s.Background(s.Hex("#e50914"))).Children(func() {
					ui.Text("▶  查看详情").Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Hex("#ffffff")))
				})
			})
		})
	})
}

func (a *app) featuredDetail(b homeBanner, active func() bool) {
	a.catalogDetail("", doubanInfo{Title: b.title, Year: b.year, CoverURL: firstNonempty(b.poster, b.backdrop), Intro: b.overview, Subtitle: b.meta}, active)
}
