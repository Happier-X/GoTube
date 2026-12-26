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
	imageURL := func(path string) string {
		if strings.HasPrefix(path, "/") {
			return strings.TrimRight(firstNonempty(base, "https://image.tmdb.org"), "/") + "/t/p/w1280" + path
		}
		return path
	}
	var out []homeBanner
	for _, item := range feed.List {
		cover := imageURL(item.Backdrop)
		if item.Title == "" || !isAllowedPlaybackURL(cover) || (item.Backdrop == item.Poster && feed.Source != "TX") {
			continue
		}
		b := homeBanner{title: item.Title, backdrop: cover, poster: imageURL(item.Poster), overview: item.Overview, year: strings.Split(item.Date, "-")[0]}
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

func (a *app) bannerCarousel(items []homeBanner) {
	slide := ui.NewSignal(0)
	view := ui.Current()
	ui.Dynamic(func() {
		i := slide.Get()
		if len(items) > 1 {
			ui.OnCleanup(view.After(8*time.Second, func() { slide.Set((i + 1) % len(items)) }))
		}
		b := items[i]
		open := func() {
			if b.doubanID != "" {
				a.openCatalogCard(b.doubanID, doubanInfo{Title: b.title, Year: b.year, CoverURL: firstNonempty(b.poster, b.backdrop), Intro: b.overview, Subtitle: b.meta})
				return
			}
			a.featured = b
			a.router.Push("/featured")
		}
		ui.Box().Label("首页轮播").Style(s.Width(s.Fill), s.Dynamic(func() s.Attr { return s.Height(min(356, max(228, view.Size().Get().Width*0.66))) }), s.Shrink(0), s.Overflow(s.Clip), s.Background(s.Palette.Surface)).Children(func() {
			if b.backdrop != "" {
				netimage.Image(b.backdrop, netimage.Options{MaxSide: 1280}).Style(s.Width(s.Fill), s.Height(s.Fill))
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
