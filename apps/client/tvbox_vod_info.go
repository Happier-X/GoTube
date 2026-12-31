// Adapted from MyDouyin ce63a428cf4f tv_state.go and tv_player.go (Apache-2.0).
package main

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type vodInfo struct {
	info            phoneTMDB
	cast, directors []string
	related         []recommendation
	missing         []string
}

func (d *vodFilm) lookupTitle() (string, int, string, bool) {
	title, season, year := tvbox.ParseVodTitle(watchText(d.hit.item.Title))
	kind := d.hit.item.TypeName
	series := season > 0 || strings.HasSuffix(kind, "剧") && kind != "喜剧" || strings.Contains(kind, "综艺")
	for _, r := range d.detail.Routes {
		if len(r.Episodes) > 1 && !strings.Contains(kind, "电影") {
			series = true
			break
		}
	}
	return title, season, firstNonempty(d.hit.item.Year, year), series
}

func (c *apiClient) vodCandidates(ctx context.Context, d *vodFilm) ([]tvbox.TMDBCandidate, *tvbox.TMDBCandidate, error) {
	title, season, year, tv := d.lookupTitle()
	if title == "" {
		return nil, nil, nil
	}
	res, err := requestJSON[struct{ Results []tvbox.TMDBCandidate }](ctx, c, "/api/tmdb/search?query="+url.QueryEscape(title))
	if err != nil {
		return nil, nil, err
	}
	items := res.Results[:0]
	for _, it := range res.Results {
		if it.ID > 0 && (it.MediaType == "movie" || it.MediaType == "tv") && firstNonempty(it.Title, it.Name) != "" {
			items = append(items, it)
		}
	}
	best := tvbox.MatchTMDB(items, title, year, tv, season)
	// The upstream ranking can suggest a loose match. Ask before displaying it.
	if best != nil {
		key := tvbox.NormalizeTitle(title)
		date := firstNonempty(best.ReleaseDate, best.FirstAirDate)
		nameMatch := key != "" && (key == tvbox.NormalizeTitle(firstNonempty(best.Title, best.Name)) || key == tvbox.NormalizeTitle(firstNonempty(best.OriginalTitle, best.OriginalName)))
		yearMatch := year == "" || strings.HasPrefix(date, year) || season > 1 && len(date) >= 4 && date[:4] <= year
		if !nameMatch || !yearMatch || tv != (best.MediaType == "tv") {
			best = nil
		}
	}
	return items, best, nil
}

func (c *apiClient) vodMetadata(ctx context.Context, it tvbox.TMDBCandidate) *vodInfo {
	id := fmt.Sprintf("%s:%d", it.MediaType, it.ID)
	param := "?cachedId=" + url.QueryEscape(id)
	out := &vodInfo{}

	// Each panel is optional. A slow or missing credits endpoint must not
	// discard a successful detail response or block playback.
	type people struct {
		Cast []struct{ Name, Character string }
		Crew []struct{ Name, Job string }
	}
	var credits people
	done := make(chan string, 3)
	go func() {
		info, err := requestJSON[phoneTMDB](ctx, c, "/api/tmdb-details"+param)
		if err != nil || info.TMDBID != id {
			done <- "详情"
			return
		}
		out.info = info
		done <- ""
	}()
	go func() {
		var err error
		credits, err = requestJSON[people](ctx, c, fmt.Sprintf("/api/tmdb/credits?id=%d&type=%s", it.ID, it.MediaType))
		if err != nil {
			done <- "演职员"
			return
		}
		done <- ""
	}()
	go func() {
		rows, err := c.watchPosters(ctx, []string{"/api/tmdb-recommendations" + param})
		if err != nil {
			done <- "推荐"
			return
		}
		out.related = relatedPosters(&searchResult{Title: firstNonempty(it.Name, it.Title)}, rows)
		done <- ""
	}()
	for range 3 {
		if msg := <-done; msg != "" {
			out.missing = append(out.missing, msg)
		}
	}
	for _, p := range credits.Cast {
		if p.Name != "" {
			name := p.Name
			if p.Character != "" {
				name += " 饰 " + p.Character
			}
			out.cast = append(out.cast, name)
			if len(out.cast) == 10 {
				break
			}
		}
	}
	for _, p := range credits.Crew {
		if p.Job == "Director" && p.Name != "" {
			out.directors = append(out.directors, p.Name)
		}
	}
	return out
}

// Source artwork goes through the same public-only dialer as CMS requests.
// Never reuse the site's authenticated transport or follow image redirects.
func (m *vodManager) art(raw string, wide bool) {
	m.artwork(raw, wide, false)
}
func (m *vodManager) artwork(raw string, wide, fill bool) {
	if !allowedVOD(raw) || m.profile.http == nil {
		return
	}
	src := ui.NewSignal[ui.ImageSource](nil)
	ctx, cancel := context.WithTimeout(m.task.ctx, 6*time.Second)
	ui.OnCleanup(cancel)
	side := 360
	if wide {
		side = 960
	}
	m.task.a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
		skip := func() {}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return skip
		}
		resp, err := m.profile.http.Do(req)
		if err != nil {
			return skip
		}
		defer resp.Body.Close()
		const limit = 5 << 20
		if resp.StatusCode != 200 || resp.ContentLength > limit {
			return skip
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(b) > limit {
			return skip
		}
		size, _, err := image.DecodeConfig(bytes.NewReader(b))
		if err != nil || size.Width <= 0 || size.Height <= 0 || size.Width > 8192 || size.Height > 8192 || size.Width*size.Height > 12_000_000 {
			return skip
		}
		img, err := ui.DecodeBitmapScaled(b, side)
		if err != nil {
			return skip
		}
		return func() { src.Set(img) }
	})
	ui.Dynamic(func() {
		if img := src.Get(); img != nil {
			el := ui.Image(func() ui.ImageSource { return img })
			if fill {
				el.Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(8))
			} else if wide {
				el.Style(s.Width(s.Fill), s.Height(160), s.Radius(10))
			} else {
				el.Style(s.Width(96), s.Height(144), s.Radius(8))
			}
		}
	})
}

func vodMetaLine(label, value string) {
	if value = strings.TrimSpace(value); value != "" {
		ui.Text(label + truncateRunes(value, 320)).Style(mutedStyle)
	}
}
func (m *vodManager) filmInfo(d *vodFilm) {
	v := d.detail.Vod
	item := d.hit.item
	title := firstNonempty(v.Title, item.Title)
	if hint, ok := m.task.a.vodNav.discoverHint(d); ok {
		item.Poster = firstNonempty(item.Poster, hint.CoverURL)
		item.Year = firstNonempty(item.Year, hint.Year)
		v.Score = firstNonempty(v.Score, hint.Score)
		v.Content = firstNonempty(v.Content, hint.Overview)
		v.Class = firstNonempty(v.Class, strings.Join(hint.Genres, " / "))
	}
	genre := strings.Join(compactPlaybackMeta(v.Area, v.Lang, item.TypeName, v.Class), " · ")
	art := func() { m.artwork(firstNonempty(v.CoverURL, item.Poster), false, true) }
	if m.task.a.mobileConfig != nil {
		catalogHeaderContent(title, "", item.Year, genre, v.Remarks, nil, art)
	} else {
		mediaRowContent(title, strings.Join(compactPlaybackMeta(item.Year, genre, v.Remarks), " · "), "", nil, art)
	}
	vodMetaLine("评分  ", v.Score)
	vodMetaLine("导演  ", v.Director)
	vodMetaLine("主演  ", v.Actor)
	catalogSynopsis(plainDescription(v.Content), ui.NewSignal(false))
}
func (m *vodManager) filmExtras(d *vodFilm, prefs settings) {
	if title, _, _, _ := d.lookupTitle(); title == "" || m.profile.api == nil {
		return
	}
	t := m.task.a.task()
	choices := ui.NewSignal[*[]tvbox.TMDBCandidate](nil)
	data := ui.NewSignal[*vodInfo](nil)
	pick := ui.NewSignal(false)
	lookup := func(selected *tvbox.TMDBCandidate) {
		if t.busy.Peek() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 15*time.Second)
		t.a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			var hits []tvbox.TMDBCandidate
			var err error
			if selected == nil {
				hits, selected, err = c.vodCandidates(ctx, d)
			}
			var meta *vodInfo
			if selected != nil {
				meta = c.vodMetadata(ctx, *selected)
			}
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set("无法查询 TMDB，请检查站点配置或稍后重试")
					return
				}
				if hits != nil {
					choices.Set(&hits)
				}
				if selected == nil && len(hits) == 0 {
					t.status.Set("没有找到匹配的影视资料")
					return
				}
				pick.Set(selected == nil)
				data.Set(meta)
			}
		})
	}
	ui.Button("从当前站点查询 TMDB 资料与推荐").Style(touchStyle).Disabled(t.busy).OnClick(func() { lookup(nil) })
	t.feedback()
	ui.Dynamic(func() {
		opts := choices.Get()
		if opts == nil || len(*opts) == 0 {
			return
		}
		if pick.Get() {
			ui.Text("请选择对应的影视条目").Style(mutedStyle)
			vodRows(*opts, func(it tvbox.TMDBCandidate) {
				label := strings.Join([]string{firstNonempty(it.Title, it.Name), it.MediaType, firstNonempty(it.ReleaseDate, it.FirstAirDate)}, " · ")
				ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() { lookup(&it) })
			})
			return
		}
		info := data.Get()
		if info == nil {
			return
		}
		ui.Button("更换匹配").Style(touchStyle).Disabled(t.busy).OnClick(func() { pick.Set(true) })
		if len(info.missing) > 0 {
			vodMetaLine("未能加载  ", strings.Join(info.missing, "、"))
		}
		x := info.info
		if !prefs.DisableBackdrop {
			m.art(x.Backdrop, true)
		}
		var tags []string
		for _, g := range x.Genres {
			tags = append(tags, g.Name)
		}
		ui.Row().Style(rowStyle).Children(func() {
			m.art(x.Poster, false)
			ui.Column().Style(s.Grow(1), s.MinWidth(0), s.Gap(4)).Children(func() {
				vodMetaLine("", x.Title)
				vodMetaLine("", x.ReleaseDate)
				vodMetaLine("TMDB  ", x.Rating)
				vodMetaLine("", strings.Join(tags, " / "))
			})
		})
		vodMetaLine("导演  ", strings.Join(info.directors, "、"))
		vodMetaLine("演员  ", strings.Join(info.cast, "、"))
		vodMetaLine("", x.Overview)
		if len(info.related) == 0 {
			return
		}
		ui.Text("相关推荐 · 点击在本机订阅中搜索").Style(mutedStyle)
		mediaGrid(info.related, func(r recommendation) {
			m.localCard(r.Title, r.Rate, r.Poster, func() { t.a.openLocalSearch(r.Title) })
		})
	})
}
