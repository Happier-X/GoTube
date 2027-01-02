package main

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A presentation-only model for GoTube's episode grid and player. In
// particular it has no site ID or playable URL for a remote API to consume.
func localEpisodeData(v tvbox.Vod, line tvbox.PlayRoute) searchResult {
	d := searchResult{Title: v.Title, Year: v.Year, TypeName: v.TypeName, Class: v.Class, Desc: v.Content, Remarks: v.Remarks, actors: v.Actor, directors: v.Director, area: v.Area, SourceName: line.Flag, Episodes: make([]string, len(line.Episodes))}
	for _, ep := range line.Episodes {
		d.EpisodeTitles = append(d.EpisodeTitles, ep.Name)
	}
	return d
}

// Selecting a line manually preserves progress only for the same unambiguous
// episode. The source selector uses opaque indices, not plugin payloads.
func (c vodCursor) matchingLines(d *vodFilm) []vodCursor {
	if _, ok := matchingVODEpisode(c.episode(), c.line(), false); !ok {
		return nil
	}
	var out []vodCursor
	_, _, _, series := c.film.lookupTitle()
	for i, r := range d.detail.Routes {
		if d == c.film && i == c.route {
			continue
		}
		if ep, ok := matchingVODEpisode(c.episode(), r, !series && len(c.line().Episodes) == 1); ok {
			out = append(out, vodCursor{d, i, slices.Index(r.Episodes, ep)})
		}
	}
	return out
}
func (m *vodManager) otherLines(ctx context.Context, st tvbox.State, c vodCursor) []vodCursor {
	out := c.matchingLines(c.film)
	if _, ok := uniqueVODEpisode(c.line(), vodLabel(c.episode())); !ok {
		return out
	}
	h := c.film.hit
	hits := c.film.alternatives
	if len(hits) == 0 {
		res, err := m.profile.search(ctx, h.searchState(st), h.item.Title)
		if err != nil {
			return out
		}
		for _, group := range res.groups {
			hits = append(hits, res.hits(group)...)
		}
	}
	tried := 0
	for _, hit := range hits {
		if ctx.Err() != nil || tried >= 8 {
			break
		}
		if hit.source.watchKey() == h.source.watchKey() || !compatibleTitle(h.item, hit.item) {
			continue
		}
		tried++
		req, stop := context.WithTimeout(ctx, androidSourceTimeout)
		film, err := m.profile.film(req, hit)
		stop()
		if err == nil && sameAndroidTitle(h.item, film.hit.item) {
			out = append(out, c.matchingLines(film)...)
		}
	}
	return out
}

type vodPicker struct {
	item                searchResult
	index               int
	choice              androidWatchChoices
	open, sources, more *ui.Signal[bool]
}

func (m *vodManager) playerPicker(c vodCursor, line vodLine, chrome *androidPlayback, play func(vodCursor, time.Duration)) *vodPicker {
	a := m.task.a
	item := localEpisodeData(c.film.detail.Vod, c.line())
	item.Title = firstNonempty(item.Title, c.film.hit.item.Title)
	item.SourceName = line.source.sel.sub.Name + " · " + line.source.page.site.Name + " · " + line.flag
	panel := &vodPicker{item: item, index: c.index, open: ui.NewSignal(false), sources: ui.NewSignal(false), more: ui.NewSignal(false)}
	choice := &panel.choice
	choice.episodes = newEpisodeView(&item, c.index)
	choice.sources = ui.NewSignalFunc([]searchResult(nil), nil)
	choice.status = ui.NewSignal("")
	choice.searching = ui.NewSignal(false)
	ctx, cancel := context.WithCancel(m.task.ctx)
	ui.OnCleanup(cancel)
	var options []vodCursor
	choice.findSources = func() {
		if choice.searching.Peek() || ctx.Err() != nil {
			return
		}
		st := *m.state.Peek()
		choice.status.Set("正在匹配同集片源…")
		choice.searching.Set(true)
		req, stop := context.WithTimeout(ctx, 25*time.Second)
		a.runRequest(ctx, stop, func(context.Context, *apiClient) func() {
			matches := m.otherLines(req, st, c)
			var labels []searchResult
			for i, next := range matches {
				src := next.film.hit.source
				labels = append(labels, searchResult{ID: fmt.Sprint(i), SourceName: src.sel.sub.Name + " · " + src.page.site.Name + " · " + next.line().Flag})
			}
			return func() {
				options = matches
				choice.sources.Set(labels)
				choice.searching.Set(false)
				choice.status.Set("")
				if len(matches) == 0 {
					choice.status.Set("没有其他可确认的同集片源")
				}
			}
		})
	}
	choice.selectEpisode = func(i int) {
		if i >= 0 && i < len(c.line().Episodes) && !m.task.busy.Peek() {
			panel.open.Set(false)
			if i != c.index {
				play(vodCursor{c.film, c.route, i}, 0)
			}
		}
	}
	choice.chooseSource = func(v searchResult) {
		i := atoi(v.ID)
		if i >= 0 && i < len(options) && !m.task.busy.Peek() {
			panel.open.Set(false)
			play(options[i], chrome.quality.position)
		}
	}
	chrome.picking = panel.open
	chrome.openFailureSources = func() { panel.show(true) }
	if runtime.GOOS == "android" {
		chrome.title = item.Title
		chrome.episode = c.episode().Name
		chrome.quick = m.prefs.quickSeconds()
		chrome.cinema = &cinemaActions{more: panel.more, sources: func() { panel.show(true) }}
		if len(item.Episodes) > 1 {
			chrome.cinema.episodes = func() { panel.show(false) }
		}
		a.androidPlaybackBackShortcut(panel.open)
	}
	return panel
}
func (p *vodPicker) show(sources bool) {
	sources = sources || len(p.item.Episodes) <= 1
	p.sources.Set(sources)
	p.open.Set(true)
	if sources && len(p.choice.sources.Peek()) == 0 {
		p.choice.findSources()
	}
}
func (p *vodPicker) render(m *vodManager, ref tvbox.FavoriteEntry, tools, back func()) {
	a := m.task.a
	if runtime.GOOS == "android" {
		facts := ui.NewSignalFunc(watchFacts{info: watchMetadata(&p.item, doubanInfo{})}, nil)
		ui.Show(func() bool { return !p.open.Get() && !a.fullscreen.Get() && !a.pipVisible() }, func() {
			a.watchInfo(&p.item, p.index, p.choice, func() { p.show(false) }, func() { m.favoriteButton(ref) }, facts)
		})
		a.androidWatchPicker(&p.item, p.index, p.open, p.sources, p.choice)
		cinemaDrawer(p.more, "播放工具", func() {
			ui.Row().Style(rowStyle).Children(func() {
				ui.Text("更多").Style(titleStyle, equalCellStyle)
				playbackIconButton("关闭更多", videoClose, videoInk, func() { p.more.Set(false) })
			})
			vodScroll(func() {
				ui.Button("详情").Style(touchStyle).OnClick(func() { p.more.Set(false); back() })
				ui.Show(a.fullscreen, func() { m.favoriteButton(ref) })
				tools()
			})
		})
		return
	}
	ui.Dialog(p.open, func(panel ui.Element) {
		panel.Style(s.Width(520), s.MaxWidth(s.Fill), s.Height(420), s.MaxHeight(s.Fill), s.Padding(12), s.Gap(8)).Children(func() {
			ui.Button("关闭").Style(touchStyle, s.AlignSelf(s.End)).OnClick(func() { p.open.Set(false) })
			watchChoiceTabs(&p.item, p.sources, p.choice)
			ui.Show(p.sources, func() { watchChoiceBody(&p.item, p.index, p.sources, p.choice) }, func() {
				vodScroll(func() { desktopEpisodes(&p.item, p.index, p.choice.selectEpisode) })
			})
		})
	})
}
