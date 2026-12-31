package lounge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

type Subscription struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type Source struct {
	ID             string                                       `json:"id"`
	Name           string                                       `json:"name"`
	SubscriptionID string                                       `json:"-"`
	Depot          string                                       `json:"-"`
	Site           tvbox.Site                                   `json:"-"`
	Open           func(context.Context) (*tvbox.Client, error) `json:"-"`
}

type Catalog struct {
	Watch         *tvbox.Store
	Subscriptions func() []Subscription
	Sources       []Source
	Aliases       map[string]string
	// Current permits a signed-in host to invalidate its shared selection.
	Current func() bool
	mu      sync.Mutex
	lists   map[string]*session
}

type request struct {
	Code, Name, Site, Keyword, ID, Flag, Title, Episode string
	EpisodeID, Quality                                  string
	Page, Position, Duration                            int
	Enabled                                             bool
}

type item struct {
	Site     string `json:"site"`
	ID       string `json:"id"`
	Title    string `json:"title"`
	Source   string `json:"source"`
	Episode  string `json:"episode,omitempty"`
	Flag     string `json:"flag,omitempty"`
	Quality  string `json:"quality,omitempty"`
	Position int    `json:"position,omitempty"`
	Duration int    `json:"duration,omitempty"`
	Updated  int64  `json:"updated,omitempty"`
}

type episode struct {
	Name  string `json:"name"`
	Flag  string `json:"flag"`
	ID    string `json:"id"`
	film  item
	value string
	index int
}

type key struct{ site, id string }
type session struct {
	results   map[key]item
	episodes  map[string]episode
	playing   episode
	qualities []string
}

var invalid = errors.New("请求无效或内容已过期")

func identifier(s string) bool {
	return s != "" && len(s) <= 512 && !strings.ContainsAny(s, "/\\:?&=#@{}[]%") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func label(s string) string {
	if len(s) > 512 || strings.Contains(s, "://") || strings.ContainsAny(s, "?=&") {
		return ""
	}
	return strings.Join(strings.Fields(s), " ")
}

func (c *Catalog) source(id string) *Source {
	for i := range c.Sources {
		if c.Sources[i].ID == id {
			return &c.Sources[i]
		}
		if c.Aliases[id] == c.Sources[i].ID {
			src := c.Sources[i]
			src.ID = id
			return &src
		}
	}
	return nil
}

func (c *Catalog) state() any {
	fav, hist := []item{}, []item{}
	entry := func(site, id, title, name string, t time.Time) item {
		if c.source(site) == nil {
			site = ""
		}
		return item{Site: site, ID: id, Title: label(title), Source: label(name), Updated: t.Unix()}
	}
	for _, v := range c.Watch.Favorites() {
		if identifier(v.VodID) {
			fav = append(fav, entry(v.SiteKey, v.VodID, v.Title, v.SiteName, v.AddedAt))
		}
	}
	for _, v := range c.Watch.History() {
		if !identifier(v.VodID) {
			continue
		}
		it := entry(v.SiteKey, v.VodID, v.Title, v.SiteName, v.UpdatedAt)
		it.Episode = label(v.EpisodeName)
		it.Flag, it.Quality = label(v.RouteFlag), label(v.Quality)
		it.Position, it.Duration = int(v.Position/time.Second), int(v.Duration/time.Second)
		hist = append(hist, it)
	}
	subs := []Subscription{}
	if c.Subscriptions != nil {
		subs = append(subs, c.Subscriptions()...)
	}
	return map[string]any{"subscriptions": subs, "sites": append([]Source{}, c.Sources...), "favorites": fav, "history": hist}
}

func (c *Catalog) device(id string) *session {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lists == nil {
		c.lists = map[string]*session{}
	}
	if c.lists[id] == nil {
		c.lists[id] = &session{results: map[key]item{}}
	}
	return c.lists[id]
}

// Only accept film IDs returned to this device or already in its library.
// Plugin-specific episode parameters stay on the host.
func (c *Catalog) film(s *session, k key) (item, bool) {
	c.mu.Lock()
	it, ok := s.results[k]
	c.mu.Unlock()
	if ok {
		return it, true
	}
	if h, found := c.Watch.LookupHistory(k.site, k.id); found {
		return item{Site: k.site, ID: k.id, Title: label(h.Title), Source: label(h.SiteName)}, true
	}
	for _, v := range c.Watch.Favorites() {
		if v.SiteKey == k.site && v.VodID == k.id {
			return item{Site: k.site, ID: k.id, Title: label(v.Title), Source: label(v.SiteName)}, true
		}
	}
	return item{}, false
}

func (c *Catalog) call(ctx context.Context, path string, q request, dev string) (any, error) {
	if c.Current != nil && !c.Current() {
		return nil, invalid
	}
	if path == "/v1/state" {
		return c.state(), nil
	}
	src := c.source(q.Site)
	if src == nil || src.Open == nil {
		return nil, invalid
	}
	s := c.device(dev)
	k := key{src.ID, q.ID}
	var movie item
	var chosen episode
	switch path {
	case "/v1/progress":
		c.mu.Lock()
		defer c.mu.Unlock()
		ep := s.playing
		if ep.ID == "" || ep.film.Site != q.Site || ep.film.ID != q.ID || q.Episode != ep.Name || q.Position < 0 || q.Duration < 0 || q.Duration > 604800 || q.Position > 604800 || (q.Duration > 0 && q.Position > q.Duration+2) {
			return nil, invalid
		}
		if q.EpisodeID != "" && q.EpisodeID != ep.ID {
			return nil, invalid
		}
		var quality string
		for _, name := range s.qualities {
			if q.Quality == name {
				quality = name
				break
			}
		}
		return struct{}{}, c.Watch.SaveHistory(tvbox.HistoryEntry{SubscriptionID: src.SubscriptionID, Depot: src.Depot, SiteKey: src.ID, SiteName: src.Name, VodID: q.ID, Title: ep.film.Title, RouteFlag: ep.Flag, EpisodeIdx: ep.index, EpisodeName: ep.Name, EpisodeKey: digestJSON(ep.Name, ep.value), Quality: quality, Position: time.Duration(q.Position) * time.Second, Duration: time.Duration(q.Duration) * time.Second})
	case "/v1/detail", "/v1/favorite":
		var ok bool
		movie, ok = c.film(s, k)
		if !ok || !identifier(q.ID) {
			return nil, invalid
		}
		if path == "/v1/favorite" {
			err := c.Watch.SetFavorite(tvbox.FavoriteEntry{SubscriptionID: src.SubscriptionID, Depot: src.Depot, SiteKey: src.ID, SiteName: src.Name, VodID: q.ID, Title: movie.Title}, q.Enabled)
			return struct{}{}, err
		}
	case "/v1/play":
		c.mu.Lock()
		chosen = s.episodes[q.ID]
		c.mu.Unlock()
		if chosen.ID == "" || chosen.film.Site != q.Site || chosen.Flag != q.Flag {
			return nil, invalid
		}
	case "/v1/search":
		q.Keyword = strings.TrimSpace(q.Keyword)
		if len(q.Keyword) > 256 || strings.IndexFunc(q.Keyword, unicode.IsControl) >= 0 || q.Page < 0 || q.Page > 1000 {
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	client, err := src.Open(ctx)
	if err != nil {
		return nil, err
	}
	switch path {
	case "/v1/search":
		var videos []tvbox.Vod
		if q.Keyword == "" {
			home, err := client.Home(ctx, src.Site)
			if err != nil {
				return nil, err
			}
			videos = home.Items
		} else {
			page, err := client.Search(ctx, src.Site, q.Keyword, max(q.Page, 1))
			if err != nil {
				return nil, err
			}
			videos = page.Items
		}
		items := []item{}
		c.mu.Lock()
		defer c.mu.Unlock()
		if len(s.results) > 800 {
			clear(s.results)
		}
		for _, v := range videos {
			if !identifier(v.ID) || v.Action != "" || v.Folder || v.SearchOnly() || label(v.Title) == "" {
				continue
			}
			it := item{Site: src.ID, ID: v.ID, Title: label(v.Title), Source: src.Name}
			s.results[key{src.ID, v.ID}] = it
			items = append(items, it)
			if len(items) == 200 {
				break
			}
		}
		return map[string]any{"items": items}, nil
	case "/v1/detail":
		d, err := client.Detail(ctx, src.Site, q.ID)
		if err != nil {
			return nil, err
		}
		if t := label(d.Vod.Title); t != "" {
			movie.Title = t
		}
		eps := []episode{}
		c.mu.Lock()
		defer c.mu.Unlock()
		s.results[k] = movie
		s.episodes = map[string]episode{}
		for _, r := range d.Routes {
			if label(r.Flag) != r.Flag {
				continue
			}
			for i, e := range r.Episodes {
				if len(e.URL) > 16384 || e.URL == "" || label(e.Name) == "" {
					continue
				}
				ep := episode{ID: rand.Text(), Name: label(e.Name), Flag: r.Flag, film: movie, value: e.URL, index: i}
				eps = append(eps, ep)
				s.episodes[ep.ID] = ep
				if len(eps) == 1000 {
					break
				}
			}
			if len(eps) == 1000 {
				break
			}
		}
		return map[string]any{"title": movie.Title, "episodes": eps}, nil
	default:
		var streams []stream
		if src.Site.Type == tvbox.SiteSpider || src.Site.Type == tvbox.SiteT4 {
			b, err := client.PlayerResponse(ctx, src.Site, chosen.Flag, chosen.value)
			if err != nil {
				return nil, err
			}
			streams = directStreams(b)
		} else if PublicURL(chosen.value) {
			streams = []stream{{URL: chosen.value}}
		}
		if len(streams) == 0 {
			return nil, invalid
		}
		c.mu.Lock()
		s.playing = chosen
		s.qualities = nil
		for _, v := range streams {
			s.qualities = append(s.qualities, v.Name)
		}
		c.mu.Unlock()
		// Older TV clients read only the first direct URL.
		return map[string]any{"url": streams[0].URL, "streams": streams}, nil
	}
}

func digestJSON(parts ...string) string { b, _ := json.Marshal(parts); return digest(string(b)) }

type stream struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func directOnly(result map[string]any) bool {
	for _, k := range []string{"parse", "jx", "header", "headers", "playUrl", "playurl"} {
		switch v := result[k].(type) {
		case nil:
		case float64:
			if v != 0 {
				return false
			}
		case string:
			if v != "" && v != "0" {
				return false
			}
		case bool:
			if v {
				return false
			}
		case map[string]any:
			if len(v) != 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func directStreams(b []byte) []stream {
	var result map[string]any
	if json.Unmarshal(b, &result) != nil || !directOnly(result) {
		return nil
	}
	if _, ok := result["url"]; !ok {
		result, _ = result["data"].(map[string]any)
		if !directOnly(result) {
			return nil
		}
	}
	values, ok := result["url"].([]any)
	if !ok {
		values = []any{result["url"]}
	}
	var out []stream
	seen := map[string]bool{}
	var pending string
	for _, v := range values {
		var raw, name string
		switch x := v.(type) {
		case string:
			raw = strings.TrimSpace(x)
			if !strings.Contains(raw, "://") {
				pending = label(raw)
				continue
			}
			name = pending
		case map[string]any:
			if directOnly(x) {
				raw, _ = x["url"].(string)
				name, _ = x["name"].(string)
			}
		}
		pending = ""
		raw = strings.TrimSpace(raw)
		if seen[raw] || !PublicURL(raw) {
			continue
		}
		seen[raw] = true
		out = append(out, stream{label(name), raw})
		if len(out) == 8 {
			break
		}
	}
	return out
}

var mediaHost = regexp.MustCompile(`^[a-z0-9.-]+\.[a-z]{2,}$`)

// Match the TV's URL policy. Media streams are fetched by the TV.
func PublicURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.Scheme != "https" || u.User != nil || u.Fragment != "" || strings.ContainsAny(raw, "\\| \r\n\t") {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return (u.Port() == "" || u.Port() == "443") && mediaHost.MatchString(h) && !strings.HasSuffix(h, ".local") && !strings.HasSuffix(h, ".localhost")
}
