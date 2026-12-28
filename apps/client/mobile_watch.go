package main

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The automatic route has no episode segment. Choosing episode zero after
// resuming another episode must mount a new player, not just change a query.
func watchPath(item searchResult, manual bool) string {
	path := "/play/" + url.PathEscape(item.Source) + "/" + url.PathEscape(item.ID) + "?resume=1" + playbackIdentityQuery(item, -1)
	if manual {
		path += "&manualSource=1"
	}
	return path
}

func (a *app) openWatch(item searchResult, manual bool) {
	switch {
	case a.mobileConfig == nil, item.Source == shortDramaSource, item.Source == "douban", item.Source == "directplay", item.live:
		a.openDetail(item.Source, item.ID)
	case item.short:
		a.openShort(item)
	default:
		a.router.Push(watchPath(item, manual))
	}
}

func watchCandidate(v, target searchResult) bool {
	return v.Source != "" && v.ID != "" && !v.live && v.Source != "directplay" && v.Source != shortDramaSource && compatibleTitle(target, v)
}

// TVBox plugins may supply the episode list only on a detail lookup.
// Never silently start a partial title match or a different season.
func (speeds sourceSpeeds) watchSource(items []searchResult, target searchResult) (searchResult, bool) {
	now := time.Now()
	var best []searchResult
	top := -1
	for _, v := range items {
		if !watchCandidate(v, target) {
			continue
		}
		// A matching year or ID outweighs the presence of a search playlist.
		// Keep a failing source available when it's the only exact match.
		priority := 0
		if sameAndroidTitle(target, v) {
			priority += 16
		}
		if len(v.Episodes) > 0 {
			priority++
		}
		if speeds.reliableBackup(v.Source, now) {
			priority += 2
		}
		if speed := speeds[v.Source]; speed.Failed && recent(now, speed.Updated, 5*time.Minute) {
			priority -= 8
		}
		if len(best) == 0 || priority > top {
			best = best[:0]
			top = priority
		}
		if priority == top {
			best = append(best, v)
		}
	}
	if len(best) == 0 {
		return searchResult{}, false
	}
	return speeds.rankSources(best, target.Year), true
}

func (a *app) watchLoading(title string, picking *ui.Signal[bool]) {
	a.androidVideoFrame().Style(s.Align(s.Center), s.Justify(s.Center)).Children(func() {
		a.phoneLoader()
		ui.Row().Style(s.Position(s.Absolute), s.Top(0), s.Left(4)).Children(func() {
			playbackIconButton("返回", upIcon, videoInk, func() { a.androidPlaybackBack(picking) })
		})
	})
	if title != "" {
		ui.Text(title).Style(titleStyle, s.Width(s.Fill), s.Padding(16, 16, 4, 16))
	}
}

var watchFill = s.RGBA(255, 255, 255, .075)
var watchMuted = s.Hex("#a7a9b4")
var watchHeading = s.Of(s.FontSize(18), s.FontWeight(s.Bold), s.TextColor(videoInk))

func watchFavorite(saved, busy *ui.Signal[bool], toggle func()) {
	ui.ButtonBase().Label(func() string {
		if saved.Get() {
			return "取消收藏"
		}
		return "收藏"
	}).Disabled(busy).OnClick(toggle).
		Style(s.Shrink(0), s.Height(44), s.Padding(0, 14), s.Radius(22), s.Justify(s.Center), s.BorderWidth(1), s.Dynamic(func() s.Attr {
			if saved.Get() {
				return s.Of(s.Background(s.RGBA(255, 90, 101, .13)), s.BorderColor(s.RGBA(255, 90, 101, .3)))
			}
			return s.Of(s.Background(watchFill), s.BorderColor(s.RGBA(255, 255, 255, .1)))
		})).Children(func() {
		ui.Row().Style(s.Align(s.Center), s.Gap(6)).Children(func() {
			ui.Dynamic(func() {
				label, icon, color := "收藏", playbackIcon("M6 4h12v17l-6-4-6 4z"), videoInk
				if saved.Get() {
					label, icon, color = "已收藏", playbackIcon("M4 12l5 5L20 6"), videoAccent
				}
				ui.Icon(icon).Style(s.Width(17), s.Height(17), s.TextColor(color))
				ui.Text(label).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(color))
			})
		})
	})
}

// The inline body is temporarily unmounted by fullscreen and the picker.
// Keep its state with this episode, never with the account or another show.
type watchPosition struct {
	body, strip *ui.ScrollState
	expanded    *ui.Signal[bool]
	centered    bool
}

func newWatchPosition() *watchPosition {
	return &watchPosition{body: ui.NewScrollState(), strip: ui.NewScrollState(), expanded: ui.NewSignal(false)}
}

func (a *app) watchInfo(d *searchResult, index int, choice androidWatchChoices, all, favorite func(), data *ui.Signal[watchFacts]) {
	position := choice.episodes.watch
	ui.ScrollView().TrackScroll(position.body).Label("影片与选集").Style(scrollBodyStyle, s.Background(s.Hex("#0a0b0e"))).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16, 16, 32, 16), s.Gap(20)).Children(func() {
			ui.Box().PassThrough(true).Style(s.Position(s.Absolute), s.Top(0), s.Left(0), s.Right(0), s.Height(180),
				ui.GradientFill(ui.LinearGradient{From: s.RGBA(255, 255, 255, .055), To: s.RGBA(255, 255, 255, 0), Angle: 180}))
			ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() {
				size := ui.Current().Size()
				ui.Row().Style(rowStyle, s.Gap(12)).Children(func() {
					ui.Text(d.Title).Role(ui.RoleHeading).Level(1).Style(equalCellStyle, s.TextColor(videoInk), s.FontWeight(s.Bold), s.Dynamic(func() s.Attr {
						if size.Get().Width < 360 {
							return s.FontSize(19)
						}
						return s.FontSize(22)
					}), s.LineHeight(1.3))
					favorite()
				})
				ui.Dynamic(func() { watchSummary(d, data.Get().info, position.expanded) })
			})
			if len(d.Episodes) > 1 {
				watchEpisodes(d, index, choice, all)
			}
			ui.Dynamic(func() {
				facts := data.Get()
				watchCast(facts.info)
				if len(facts.related) > 0 {
					ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
						ui.Text("相关推荐").Style(watchHeading)
						mobileGrid(facts.related, 10, a.recommendationCard)
					})
				}
			})
		})
	})
}

func watchSummary(d *searchResult, info doubanInfo, expanded *ui.Signal[bool]) {
	genre := firstNonempty(strings.Join(info.Genres[:min(4, len(info.Genres))], " / "), d.Class, d.TypeName)
	meta := compactPlaybackMeta(firstNonempty(info.Year, d.Year), strings.Join(info.Countries, " / "), genre, firstNonempty(d.Remarks, info.EpisodeInfo))
	score := info.Rating != nil && info.Rating.Value > 0
	if score || len(meta) > 0 {
		ui.Row().Style(rowStyle, s.Gap(8)).Children(func() {
			if score {
				ui.Text(fmt.Sprintf("★ %.1f", info.Rating.Value)).Style(s.TextColor(s.Hex("#ffca67")), s.FontSize(13), s.FontWeight(s.Bold))
			}
			ui.Text(strings.Join(meta, "  ·  ")).Style(equalCellStyle, s.TextColor(watchMuted), s.FontSize(13), s.LineHeight(1.45))
		})
	}
	desc := plainDescription(firstNonempty(info.Intro, d.Desc))
	credits := len(info.Directors)+len(info.Actors) > 0
	if desc == "" && !credits {
		return
	}
	if desc == "" {
		desc = "演职员"
	}
	ui.Row().Style(rowStyle, s.Gap(8), s.Align(s.Start), s.Padding(6, 0, 0, 0)).Children(func() {
		ui.Text(desc).Style(equalCellStyle, s.FontSize(14), s.LineHeight(1.65), s.TextColor(s.Hex("#bec0ca")), s.Dynamic(func() s.Attr {
			if expanded.Get() {
				return s.MaxLines(0)
			}
			return s.MaxLines(2)
		}))
		if credits || len([]rune(desc)) > 30 {
			ui.ButtonBase().Label("切换简介").Style(s.Width(36), s.Height(36), s.Radius(18), s.Shrink(0), s.Background(watchFill), s.Align(s.Center), s.Justify(s.Center)).OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
				ui.Dynamic(func() {
					path := "M5 9l7 7 7-7"
					if expanded.Get() {
						path = "M5 15l7-7 7 7"
					}
					ui.Icon(playbackIcon(path)).Style(s.Width(18), s.Height(18), s.TextColor(watchMuted))
				})
			})
		}
	})
	if credits {
		ui.Show(expanded, func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(12), s.Background(watchFill), s.Radius(12)).Children(func() { catalogCredits(&info) })
		})
	}
}

func watchEpisodes(d *searchResult, index int, choice androidWatchChoices, all func()) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Row().Style(rowStyle).Children(func() {
			ui.Text("选集").Style(watchHeading)
			ui.Textf("共 %d 集", len(d.Episodes)).Style(equalCellStyle, s.FontSize(12), s.TextColor(watchMuted))
			ui.ButtonBase().Label("全部选集").OnClick(all).Style(s.Height(44), s.Justify(s.Center)).Children(func() {
				ui.Row().Style(s.Align(s.Center), s.Gap(2)).Children(func() {
					ui.Text("全部选集").Style(s.FontSize(14), s.TextColor(watchMuted))
					ui.Icon(playbackIcon("M9 5l7 7-7 7")).Style(s.Width(16), s.Height(16), s.TextColor(watchMuted))
				})
			})
		})
		ui.Dynamic(func() {
			hidden := choice.episodes.hidden.Get()
			var indices []int
			current := 0
			named := false
			for i := range d.Episodes {
				if hidden[i] && i != index {
					continue
				}
				if i == index {
					current = len(indices)
				}
				indices = append(indices, i)
				if text := rawEpisode(d, i); !named && text != "" && !episodeNumber.MatchString(text) && !seasonEpisode.MatchString(text) {
					named = true
				}
			}
			choice.episodes.watch.episodeStrip(d, index, indices, current, named, choice.selectEpisode)
		})
	})
}

// Keep the scroll extent of the entire series, mounting only nearby cells.
func (w *watchPosition) episodeStrip(d *searchResult, index int, indices []int, current int, named bool, selectEpisode func(int)) {
	width := 52
	if named {
		width = 156
	}
	stride := width + 8
	pos := w.strip
	strip := ui.Row().Label("横向选集").Role(ui.RoleScroll).TrackScroll(pos).Style(s.Width(s.Fill), s.Height(52), s.Overflow(s.ScrollX), s.Shrink(0))
	start := ui.NewMemo(func() int { return max(0, int(pos.X())/stride/10*10-20) })
	strip.Children(func() {
		ui.Dynamic(func() {
			from := min(start.Get(), len(indices))
			to := min(len(indices), from+60)
			space := func(count int) {
				if count > 0 {
					ui.Box().Style(s.Width(count*stride), s.Shrink(0))
				}
			}
			space(from)
			for _, i := range indices[from:to] {
				label := episodeLabel(d, i)
				background, color := watchFill, videoInk
				if i == index {
					label = "正在播放 " + label
					background = s.Hex("#e50914")
				}
				b := ui.ButtonBase().Label(label).AccessSelected(func() bool { return i == index }).Style(s.Width(width), s.Height(52), s.Shrink(0), s.Radius(10), s.Background(background), s.Justify(s.Center), s.Padding(0, 8))
				if i != index {
					b.OnClick(func() { selectEpisode(i) })
				}
				b.Children(func() {
					if named {
						ui.Textf("第 %d 集", i+1).Style(s.FontSize(12), s.TextColor(s.RGBA(255, 255, 255, .72)))
						ui.Text(episodeLabel(d, i)).Style(s.SingleLine(true), s.Width(s.Fill), s.FontSize(14), s.TextColor(color))
					} else {
						ui.Text(compactEpisode(d, i)).Style(s.TextAlign(s.Center), s.Width(s.Fill), s.FontSize(15), s.FontWeight(s.Bold), s.TextColor(color), s.SingleLine(true))
					}
				})
				if i != indices[len(indices)-1] {
					ui.Box().Style(s.Width(8), s.Shrink(0))
				}
			}
			if to < len(indices) {
				ui.Box().Style(s.Width((len(indices)-to)*stride-8), s.Shrink(0))
			}
		})
	})
	if !w.centered {
		ui.Effect(func() {
			if pos.MaxX() > 0 && !w.centered {
				w.centered = true
				pos.ScrollTo(float32(current*stride)-(strip.Bounds().W-float32(width))/2, 0)
			}
		})
	}
}
