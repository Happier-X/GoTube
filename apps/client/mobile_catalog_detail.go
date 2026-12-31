package main

import (
	"fmt"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/netimage"
)

func catalogHeader(title, poster, year, genre, status string, info *doubanInfo) {
	catalogHeaderContent(title, poster, year, genre, status, info, nil)
}
func catalogHeaderContent(title, poster, year, genre, status string, info *doubanInfo, art func()) {
	var original, rating string
	if info != nil {
		original = info.Original
		if len(info.Genres) > 0 {
			genre = strings.Join(info.Genres, " / ")
		} else if genre == info.Subtitle && strings.Contains(genre, year) {
			year = ""
		}
		if info.Rating != nil && info.Rating.Value > 0 {
			rating = fmt.Sprintf("★ %.1f", info.Rating.Value)
		}
		if status == "" && info.EpisodeCount > 0 {
			status = fmt.Sprintf("共 %d 集", info.EpisodeCount)
		}
	}
	ui.Row().Style(rowStyle, s.Gap(14), s.Align(s.Center)).Children(func() {
		ui.Box().Style(s.Width(100), s.Height(150), s.Shrink(0), s.Radius(10), s.Overflow(s.Clip), s.Background(s.Palette.Surface)).Children(func() {
			if art != nil {
				art()
			} else if isAllowedPlaybackURL(poster) {
				netimage.Image(poster, netimage.Options{MaxSide: 360}).Style(s.Width(s.Fill), s.Height(s.Fill), s.Radius(10))
			}
		})
		ui.Column().Style(equalCellStyle, s.Gap(6)).Children(func() {
			ui.Text(title).Role(ui.RoleHeading).Level(1).Style(s.Width(s.Fill), s.FontWeight(s.Bold), s.FontSize(22))
			if original != "" && original != title {
				ui.Text(original).Style(mutedStyle, s.SingleLine(true), s.FontSize(12), s.Width(s.Fill))
			}
			if rating != "" {
				ui.Text(rating).Style(s.FontSize(14), s.FontWeight(s.Bold), s.TextColor(s.Hex("#ffc857")))
			}
			if meta := compactPlaybackMeta(year, genre); len(meta) > 0 {
				ui.Text(strings.Join(meta, " · ")).Style(mutedStyle, s.FontSize(13), s.Width(s.Fill))
			}
			if status != "" {
				ui.Text(status).Style(s.FontSize(13), s.Width(s.Fill))
			}
		})
	})
}

func catalogSynopsis(desc string, expanded *ui.Signal[bool]) {
	if desc == "" {
		return
	}
	const limit = 80
	text := []rune(desc)
	ui.Column().Style(s.Width(s.Fill), s.Gap(2)).Children(func() {
		ui.Text(func() string {
			if len(text) > limit && !expanded.Get() {
				return string(text[:limit]) + "…"
			}
			return desc
		}).Style(s.Width(s.Fill), s.FontSize(14))
		if len(text) > limit {
			ui.ButtonBase().Label("切换简介").Style(s.Height(36), s.AlignSelf(s.Start), s.MinWidth(60)).OnClick(func() { expanded.Set(!expanded.Peek()) }).Children(func() {
				ui.Text(func() string {
					if expanded.Get() {
						return "收起"
					}
					return "展开"
				}).Style(s.TextColor(s.Palette.Accent))
			})
		}
	})
}

func catalogCredits(data *doubanInfo) {
	if data == nil {
		return
	}
	row := func(label string, people []doubanPerson) {
		var names []string
		for _, p := range people {
			if p.Name != "" {
				names = append(names, p.Name)
			}
			if len(names) == 5 {
				break
			}
		}
		if len(names) > 0 {
			ui.Text(label+"  "+strings.Join(names, " / ")).Style(mutedStyle, s.Width(s.Fill), s.FontSize(13))
		}
	}
	row("导演", data.Directors)
	row("主演", data.Actors)
}
