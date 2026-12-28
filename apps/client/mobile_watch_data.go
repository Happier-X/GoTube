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

type watchFacts struct {
	info    doubanInfo
	related []recommendation
}

type watchCache struct {
	key   string
	saved time.Time
	items []recommendation
}

func relatedPosters(d *searchResult, items []recommendation) []recommendation {
	seen := map[string]bool{"": true, titleKey(d.Title): true}
	var out []recommendation
	for _, v := range items {
		key := titleKey(v.Title)
		if seen[key] || !isAllowedPlaybackURL(v.Poster) || d.DoubanID > 0 && v.ID == fmt.Sprint(d.DoubanID) {
			continue
		}
		seen[key] = true
		out = append(out, v)
		if len(out) == 9 {
			break
		}
	}
	return out
}

func watchPeople(raw string) []doubanPerson {
	var names []string
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "[") {
		if json.Unmarshal([]byte(raw), &names) != nil {
			return nil
		}
	} else {
		names = strings.FieldsFunc(raw, func(r rune) bool { return strings.ContainsRune(",，、/;；|", r) })
	}
	var people []doubanPerson
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name != "" && name != "未知" && name != "暂无" {
			people = append(people, doubanPerson{Name: name})
		}
		if len(people) == 24 {
			break
		}
	}
	return people
}

func watchMetadata(d *searchResult, info doubanInfo) doubanInfo {
	if len(info.Actors) == 0 {
		info.Actors = watchPeople(d.actors)
	}
	if len(info.Directors) == 0 {
		info.Directors = watchPeople(d.directors)
	}
	if len(info.Countries) == 0 && d.area != "" && d.area != "未知" {
		info.Countries = []string{d.area}
	}
	return info
}

// Metadata never delays the first frame. Reuse the catalog entry and the
// last recommendation shelf across episode changes on this client.
func (a *app) watchData(d *searchResult, hooks *androidRecoveryHooks) *ui.Signal[watchFacts] {
	client := a.api
	if hooks == nil || d.short || client.scope.special(d.Source) {
		return ui.NewSignalFunc(watchFacts{info: watchMetadata(d, doubanInfo{})}, nil)
	}
	id := fmt.Sprint(d.DoubanID)
	card := client.catalogCards[id]
	valid := d.DoubanID > 0 && recent(time.Now(), card.saved, 15*time.Minute) && compatibleTitle(*d, searchResult{Title: card.data.Title, Year: card.data.Year})
	var facts watchFacts
	if valid {
		facts.info = card.data
	}
	facts.info = watchMetadata(d, facts.info)
	paths := a.mobileConfig.Peek().recommendationPaths(d)
	key := phoneKey(d.Source, d.ID, strings.Join(paths, "|"))
	cached := client.watchCache
	reuse := cached.key == key && recent(time.Now(), cached.saved, 10*time.Minute)
	if reuse {
		facts.related = cached.items
	}
	data := ui.NewSignalFunc(facts, nil)
	if (d.DoubanID <= 0 || valid && card.full) && (reuse || len(paths) == 0) {
		return data
	}
	ready := ui.NewSignal(false)
	previous := hooks.afterAdvance
	hooks.afterAdvance = func() {
		if previous != nil {
			previous()
		}
		ready.Set(true)
	}
	ui.Show(ready, func() {
		if d.DoubanID > 0 && (!valid || !card.full) {
			a.load(func(ctx context.Context, c *apiClient) func() {
				info, err := c.subjectInfo(ctx, id)
				return func() {
					if err != nil || c.scope.special(d.Source) || !compatibleTitle(*d, searchResult{Title: info.Title, Year: info.Year}) {
						return
					}
					c.rememberCatalogCard(id, info, true)
					next := data.Peek()
					next.info = watchMetadata(d, info)
					data.Set(next)
				}
			})
		}
		if !reuse && len(paths) > 0 {
			a.load(func(ctx context.Context, c *apiClient) func() {
				rows, err := c.watchPosters(ctx, paths)
				return func() {
					if err != nil || c.scope.special(d.Source) {
						return
					}
					next := data.Peek()
					next.related = relatedPosters(d, rows)
					c.watchCache = watchCache{key, time.Now(), next.related}
					data.Set(next)
				}
			})
		}
	})
	return data
}

func watchCast(info doubanInfo) {
	type person struct{ name, role, avatar string }
	var people []person
	seen := map[string]bool{"": true}
	add := func(group []doubanPerson, role string) {
		for _, v := range group {
			name := strings.TrimSpace(v.Name)
			if len(people) >= 24 {
				break
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			people = append(people, person{name, firstNonempty(v.Role, role), v.Photo})
		}
	}
	add(info.Directors, "导演")
	add(info.Actors, "演员")
	if len(people) == 0 {
		return
	}
	ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
		ui.Text("演职员").Style(watchHeading)
		homeShelf("演职员列表", 72, people, func(p person) {
			ui.Column().Style(s.Width(s.Fill), s.Align(s.Center), s.Gap(5)).Children(func() {
				ui.Box().Style(s.Width(56), s.Height(56), s.Radius(28), s.Background(watchFill), s.Align(s.Center), s.Justify(s.Center), s.Overflow(s.Clip)).Children(func() {
					ui.Text(string([]rune(p.name)[0])).Style(s.FontSize(20), s.TextColor(watchMuted))
					if isAllowedPlaybackURL(p.avatar) {
						netimage.Image(p.avatar, netimage.Options{MaxSide: 144}).Style(videoOverlay, s.Width(56), s.Height(56), s.Radius(28))
					}
				})
				ui.Text(p.name).Style(s.Width(s.Fill), s.TextAlign(s.Center), s.SingleLine(true), s.TextColor(videoInk), s.FontSize(13))
				ui.Text(p.role).Style(s.Width(s.Fill), s.TextAlign(s.Center), s.SingleLine(true), s.TextColor(watchMuted), s.FontSize(12))
			})
		})
	})
}
