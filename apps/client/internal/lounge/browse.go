package lounge

import (
	"context"
	"crypto/rand"
	"strings"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Only send display strings and random references to the TV. The host
// supplies the original category, filter keys and values to its plugin.
type directory struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	site, value string
	filters     []dimension
}

type dimension struct {
	Name    string   `json:"name"`
	Options []string `json:"options"`
	key     string
	values  []string
}

func dimensions(filters []tvbox.Filter) []dimension {
	var out []dimension
	for _, f := range filters {
		if len(out) >= 10 {
			break
		}
		if !identifier(f.Key) || len(f.Key) > 64 || label(f.Name) == "" {
			continue
		}
		d := dimension{Name: label(f.Name), key: f.Key}
		for _, o := range f.Options {
			if len(d.values) >= 40 {
				break
			}
			if o.Value == "" || len(o.Value) > 256 || label(o.Name) == "" {
				continue
			}
			d.Options = append(d.Options, label(o.Name))
			d.values = append(d.values, o.Value)
		}
		if len(d.values) > 0 {
			out = append(out, d)
		}
	}
	return out
}

func (c *Catalog) lookupDirectory(s *session, q request) (directory, map[string]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, d := range s.directories {
		if d.ID != q.Category || d.site != q.Site {
			continue
		}
		if len(q.Filters) > len(d.filters) {
			return directory{}, nil, invalid
		}
		params := make(map[string]string)
		for i, choice := range q.Filters {
			f := d.filters[i]
			if choice < 0 || choice > len(f.values) {
				return directory{}, nil, invalid
			}
			if choice > 0 {
				params[f.key] = f.values[choice-1]
			}
		}
		return d, params, nil
	}
	return directory{}, nil, invalid
}

func (c *Catalog) browse(ctx context.Context, client *tvbox.Client, src *Source, s *session, q request) (any, error) {
	var videos []tvbox.Vod
	var cats []tvbox.Category
	var filters []dimension
	var parent string
	more := false
	switch {
	case q.Category != "":
		d, params, err := c.lookupDirectory(s, q)
		if err != nil {
			return nil, err
		}
		page, err := client.Category(ctx, src.Site, d.value, max(1, q.Page), params)
		if err != nil {
			return nil, err
		}
		videos, more, filters, parent = page.Items, page.HasMore, d.filters, d.value
	case q.Keyword != "":
		page, err := client.Search(ctx, src.Site, q.Keyword, max(1, q.Page))
		if err != nil {
			return nil, err
		}
		videos, more = page.Items, page.HasMore
	default:
		home, err := client.Home(ctx, src.Site)
		if err != nil {
			return nil, err
		}
		cats, videos = home.Categories, home.Items
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(s.results) > 800 {
		clear(s.results)
	}
	dirs := []directory{}
	seen := map[string]bool{}
	addDir := func(id, name string, dims []tvbox.Filter) {
		if len(dirs) >= 100 || id == "" || id == parent || seen[id] || len(id) > 2048 || label(name) == "" || strings.IndexFunc(id, unicode.IsControl) >= 0 {
			return
		}
		seen[id] = true
		d := directory{ID: rand.Text(), Name: label(name), site: src.ID, value: id}
		if src.Site.Type == tvbox.SiteSpider || src.Site.Type == tvbox.SiteT4 {
			d.filters = dimensions(dims)
		}
		dirs = append(dirs, d)
	}
	for _, cat := range cats {
		addDir(cat.ID, cat.Name, cat.Filters)
	}
	items := []item{}
	for _, v := range videos {
		if v.Action != "" || v.SearchOnly() || label(v.Title) == "" || len(v.ID) > 8192 {
			continue
		}
		if v.Folder {
			addDir(v.ID, v.Title, nil)
			continue
		}
		it := item{Site: src.ID, ID: v.ID, Title: label(v.Title), Source: src.Name}
		it.identify(v)
		if !identifier(v.ID) {
			// A DRPY detail ID may contain a URL or a JSON payload. Permit
			// playback but never put it in persistent history or favorites.
			it.Temporary, it.detailID, it.ID = true, v.ID, "tmp:"+rand.Text()
		}
		s.results[key{src.ID, it.ID}] = it
		items = append(items, it)
		if len(items) == 200 {
			break
		}
	}
	s.directories = append(s.directories, dirs...)
	if len(s.directories) > 500 {
		s.directories = append([]directory(nil), s.directories[len(s.directories)-500:]...)
	}
	return map[string]any{"items": items, "categories": dirs, "filters": filters, "more": more}, nil
}
