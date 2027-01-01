package lounge

import (
	"context"
	"crypto/rand"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func (it *item) identify(v tvbox.Vod) {
	if v.Year != "" {
		it.year = v.Year
	}
	if v.DoubanID != "" && v.DoubanID != "0" {
		it.douban = v.DoubanID
	}
}

func (it item) matches(v tvbox.Vod) bool {
	return !v.Folder && v.Action == "" && strings.EqualFold(it.Title, label(v.Title)) &&
		(it.year == "" || v.Year == "" || it.year == v.Year) &&
		(it.douban == "" || v.DoubanID == "" || v.DoubanID == "0" || it.douban == v.DoubanID)
}

// Only the issued episode supplies identity. A TV can exclude sites but
// cannot supply the search term, target site or plugin parameters.
func (c *Catalog) elsewhere(ctx context.Context, s *session, dev string, from episode, q request) (any, error) {
	original := from.film
	if from.matchKey == "" || original.Title == "" || len(original.Title) > 256 || len(q.Exclude) > 8 {
		return nil, invalid
	}
	skip := map[string]bool{original.Site: true, c.Aliases[original.Site]: true}
	for _, id := range q.Exclude {
		skip[id] = true
		skip[c.Aliases[id]] = true
	}
	budget := 20000
	if q.BudgetMS > 0 {
		budget = min(q.BudgetMS, budget)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(budget)*time.Millisecond)
	defer cancel()
	attempts := 0
	for i := range c.Sources {
		src := &c.Sources[i]
		if skip[src.ID] || src.Open == nil || tvbox.IsConfigCenterSite(src.Site) {
			continue
		}
		if ctx.Err() != nil || attempts >= 8 || (c.Current != nil && !c.Current()) {
			break
		}
		attempts++
		probe, stop := context.WithTimeout(ctx, 5*time.Second)
		movie, eps, match := c.matchSite(probe, src, from)
		stop()
		if match != "" && ctx.Err() == nil {
			return c.publishDetail(s, dev, movie, eps, from.ID, match)
		}
	}
	return nil, invalid
}

func (c *Catalog) matchSite(ctx context.Context, src *Source, from episode) (item, []episode, string) {
	client, err := src.Open(ctx)
	if err != nil {
		return item{}, nil, ""
	}
	original := from.film
	page, err := client.Search(ctx, src.Site, original.Title, 1)
	if err != nil {
		return item{}, nil, ""
	}
	var hit tvbox.Vod
	for _, v := range page.Items {
		if v.SearchOnly() || len(v.ID) > 8192 || !original.matches(v) {
			continue
		}
		if hit.ID != "" && hit.ID != v.ID {
			return item{}, nil, ""
		}
		hit = v
	}
	if hit.ID == "" {
		return item{}, nil, ""
	}
	d, err := client.Detail(ctx, src.Site, hit.ID)
	if err != nil || !original.matches(d.Vod) || ctx.Err() != nil {
		return item{}, nil, ""
	}
	movie := item{Site: src.ID, Source: src.Name, ID: hit.ID, Title: label(d.Vod.Title), year: original.year, douban: original.douban}
	movie.identify(hit)
	if !movie.matches(d.Vod) {
		return item{}, nil, ""
	}
	movie.identify(d.Vod)
	if !identifier(hit.ID) {
		movie.Temporary, movie.detailID, movie.ID = true, hit.ID, "tmp:"+rand.Text()
	}
	eps := episodesFor(movie, d.Routes)
	hist, _ := c.Watch.LookupHistory(src.ID, movie.ID)
	var match string
	for _, ep := range eps {
		if ep.matchKey == "" || !(from.movie && ep.movie || from.matchKey == ep.matchKey) {
			continue
		}
		if match == "" || ep.Flag == hist.RouteFlag {
			match = ep.ID
		}
		if ep.Flag == hist.RouteFlag {
			break
		}
	}
	return movie, eps, match
}
