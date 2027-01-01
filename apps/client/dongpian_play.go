package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Route preferences from the Dongpian 0.1.8 manifest. Actual qualities are
// always supplied by the episode, never synthesized from this list.
var dpRoutes = []struct{ name, provider string }{
	{"智能优选", ""}, {"1080P-官方V", "official-v"}, {"1080P-官方S", "bytevod-lv3"},
	{"专享4K-Y", "bytevod-lv5"}, {"海外-官方C", "bytevod-cloudflare"}, {"备用直连", "direct"},
}

type dpStream struct {
	URL, Selected, Danmaku, Route string
	Qualities                     []streamQuality
	Routes                        []string
}
type dpLine struct {
	ID, Label, URL, Quality string
	Provider                string   `json:"provider_id"`
	Kind                    string   `json:"url_kind"`
	Resolve                 bool     `json:"resolve_required"`
	Weight                  cmsValue `json:"preference_weight"`
}

func (l dpLine) ticketed() bool {
	return l.Resolve || l.Kind == "resolve_ticket" || strings.HasPrefix(l.URL, "resolve://")
}
func (l dpLine) matches(provider string) bool {
	if provider == "direct" {
		return !l.ticketed()
	}
	return provider == "" || strings.EqualFold(l.Provider, provider) || strings.EqualFold(l.ID, provider)
}
func (l dpLine) weight() int { n, _ := strconv.Atoi(string(l.Weight)); return n }

func (c *dpClient) resolve(ctx context.Context, line dpLine) (string, error) {
	if !line.ticketed() {
		return line.URL, nil
	}
	ticket := strings.TrimSpace(strings.TrimPrefix(line.URL, "resolve://"))
	if ticket == "" || strings.Contains(ticket, "://") {
		return "", errDPResponse
	}
	var res struct {
		URL  string
		Line dpLine
	}
	if err := c.call(ctx, "playback/resolve-line?view=compact", map[string]string{"ticket": ticket}, &res); err != nil {
		return "", err
	}
	return firstNonempty(res.Line.URL, res.URL), nil
}
func (c *dpClient) video(ctx context.Context, d *tvbox.VodDetail, route, index int, quality, base string) (*libraryPlayback, *dpStream, error) {
	if d == nil || route < 0 || route >= len(d.Routes) || route >= len(dpRoutes) || index < 0 || index >= len(d.Routes[route].Episodes) {
		return nil, nil, errors.New("请选择有效的线路和集数")
	}
	ep := d.Routes[route].Episodes[index]
	var reply struct {
		Lines   []dpLine
		Options []dpLine `json:"line_options"`
		Current struct {
			ID        string
			EpisodeID string `json:"episode_id"`
		} `json:"current_episode"`
	}
	if err := c.call(ctx, "playback/resolve/"+url.PathEscape(ep.URL)+"?view=compact", nil, &reply); err != nil {
		return nil, nil, err
	}
	lines := reply.Options
	if len(lines) == 0 {
		lines = reply.Lines
	}
	lines = slices.DeleteFunc(lines, func(l dpLine) bool { return l.URL == "" || (!l.ticketed() && !cmsMediaURL(l.URL)) })
	slices.SortStableFunc(lines, func(a, b dpLine) int { return cmp.Compare(b.weight(), a.weight()) })
	stream := &dpStream{Danmaku: firstNonempty(reply.Current.ID, reply.Current.EpisodeID), Route: d.Routes[route].Flag}
	for _, r := range dpRoutes {
		if slices.ContainsFunc(lines, func(l dpLine) bool { return l.matches(r.provider) }) {
			stream.Routes = append(stream.Routes, r.name)
		}
	}
	// Never use a ticket or temporary media URL as a selection key.
	counts := map[string]int{}
	var candidates []int
	for i, line := range lines {
		name := firstNonempty(line.Label, line.Quality, line.Provider, fmt.Sprintf("画质 %d", i+1))
		key := firstNonempty(line.ID, line.Provider) + "|" + name
		counts[key]++
		id := fmt.Sprintf("%s|%d", key, counts[key])
		stream.Qualities = append(stream.Qualities, streamQuality{Name: name, URL: id})
		if quality != "" {
			if quality == id {
				candidates = append(candidates, i)
			}
		} else if line.matches(dpRoutes[route].provider) {
			candidates = append(candidates, i)
		}
	}
	if route == 0 && quality == "" {
		slices.SortStableFunc(candidates, func(a, b int) int {
			if lines[a].ticketed() == lines[b].ticketed() {
				return 0
			}
			if lines[a].ticketed() {
				return -1
			}
			return 1
		})
	}
	var last error
	attempts := 0
	for _, i := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if lines[i].ticketed() {
			if attempts >= 3 {
				continue
			}
			attempts++
		}
		raw, err := c.resolve(ctx, lines[i])
		if errors.Is(err, errDPSignature) {
			return nil, nil, err
		}
		if err != nil {
			last = err
			continue
		}
		if !cmsMediaURL(raw) || platformMediaURLProblem(raw, base) != "" {
			continue
		}
		stream.Selected = stream.Qualities[i].URL
		stream.URL = raw
		return &libraryPlayback{title: strings.TrimSpace(d.Vod.Title + " " + ep.Name), media: raw}, stream, nil
	}
	if last == nil {
		last = errors.New("当前画质或线路暂不可用，请切换线路")
	}
	return nil, nil, last
}
