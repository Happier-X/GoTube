package lounge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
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
	Dialogs       tvbox.CompanionUIService
	login         *loginJob
	closed        bool
	Watch         *tvbox.Store
	Subscriptions func() []Subscription
	Sources       []Source
	Aliases       map[string]string
	// Current permits a signed-in host to invalidate its shared selection.
	Current func() bool
	mu      sync.Mutex
	lists   map[string]*session
	media   *http.Client
}

type request struct {
	Scan                                                bool
	Ticket                                              string
	Code, Name, Site, Keyword, ID, Flag, Title, Episode string
	EpisodeID, Quality                                  string
	Category                                            string
	Filters                                             []int
	Page, Position, Duration                            int
	Enabled                                             bool
	Exclude                                             []string
	BudgetMS                                            int
}

type item struct {
	Site         string `json:"site"`
	ID           string `json:"id"`
	Title        string `json:"title"`
	Source       string `json:"source"`
	Episode      string `json:"episode,omitempty"`
	Flag         string `json:"flag,omitempty"`
	Quality      string `json:"quality,omitempty"`
	Position     int    `json:"position,omitempty"`
	Duration     int    `json:"duration,omitempty"`
	Updated      int64  `json:"updated,omitempty"`
	Temporary    bool   `json:"temporary,omitempty"`
	detailID     string
	year, douban string
}

type episode struct {
	Name          string   `json:"name"`
	Flag          string   `json:"flag"`
	ID            string   `json:"id"`
	Route         int      `json:"route"`
	Number        int      `json:"number"`
	Alternates    []string `json:"alternates,omitempty"`
	film          item
	value         string
	checkpointKey string
	index         int
	generated     bool
	matchKey      string
	movie         bool
}

type key struct{ site, id string }
type session struct {
	results     map[key]item
	episodes    map[string]episode
	playing     episode
	qualities   []string
	directories []directory
	playback    *playbackRoutes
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
	if path == "/v1/logincancel" {
		return c.loginStatus(dev, q.Ticket, true)
	}
	if c.Current != nil && !c.Current() {
		c.mu.Lock()
		c.stopLoginLocked("")
		c.mu.Unlock()
		return nil, invalid
	}
	if path == "/v1/loginpoll" {
		return c.loginStatus(dev, q.Ticket, false)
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
		if ep.ID == "" || ep.film.Temporary || ep.film.Site != q.Site || ep.film.ID != q.ID || q.Episode != ep.Name || q.Position < 0 || q.Duration < 0 || q.Duration > 604800 || q.Position > 604800 || (q.Duration > 0 && q.Position > q.Duration+2) {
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
		h := tvbox.HistoryEntry{
			SubscriptionID: src.SubscriptionID, Depot: src.Depot, SiteKey: src.ID, SiteName: src.Name,
			VodID: q.ID, Title: ep.film.Title, RouteFlag: ep.Flag, EpisodeIdx: ep.index,
			EpisodeKey: ep.checkpointKey, Quality: quality, Position: time.Duration(q.Position) * time.Second,
			Duration: time.Duration(q.Duration) * time.Second,
			Finished: q.Duration > 0 && q.Position >= q.Duration,
		}
		if !ep.generated {
			h.EpisodeName = ep.Name
		}
		return struct{}{}, c.Watch.SaveHistory(h)
	case "/v1/detail", "/v1/favorite":
		var ok bool
		movie, ok = c.film(s, k)
		if !ok || (!movie.Temporary && !identifier(q.ID)) {
			return nil, invalid
		}
		if path == "/v1/favorite" {
			if movie.Temporary {
				return nil, invalid
			}
			err := c.Watch.SetFavorite(tvbox.FavoriteEntry{SubscriptionID: src.SubscriptionID, Depot: src.Depot, SiteKey: src.ID, SiteName: src.Name, VodID: q.ID, Title: movie.Title}, q.Enabled)
			return struct{}{}, err
		}
	case "/v1/play", "/v1/elsewhere":
		c.mu.Lock()
		chosen = s.episodes[q.ID]
		c.mu.Unlock()
		if chosen.ID == "" || chosen.film.Site != q.Site || chosen.Flag != q.Flag {
			return nil, invalid
		}
		if path == "/v1/elsewhere" {
			return c.elsewhere(ctx, s, dev, chosen, q)
		}
		if q.BudgetMS > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, time.Duration(min(q.BudgetMS, 40000))*time.Millisecond)
			defer cancel()
		}
	case "/v1/search":
		q.Keyword = strings.TrimSpace(q.Keyword)
		if len(q.Keyword) > 256 || strings.IndexFunc(q.Keyword, unicode.IsControl) >= 0 || q.Page < 0 || q.Page > 1000 || (q.Category != "" && q.Keyword != "") || (q.Category == "" && len(q.Filters) > 0) {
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
		return c.browse(ctx, client, src, s, q)
	case "/v1/detail":
		id := q.ID
		if movie.Temporary {
			id = movie.detailID
		}
		d, err := client.Detail(ctx, src.Site, id)
		if err != nil {
			return nil, err
		}
		if t := label(d.Vod.Title); t != "" {
			movie.Title = t
		}
		movie.identify(d.Vod)
		return c.publishDetail(s, dev, movie, episodesFor(movie, d.Routes), "", "")
	default:
		if q.Scan && c.Dialogs != nil && src.Site.Type == tvbox.SiteSpider && !src.Site.IsJSSpider() && tvbox.NetdiskLine(chosen.Flag) {
			return c.startLogin(src, client, s, dev, chosen)
		}
		return c.play(ctx, src, client, s, dev, chosen)
	}
}

func episodesFor(movie item, routes []tvbox.PlayRoute) []episode {
	eps := []episode{}
	for route, r := range routes {
		if label(r.Flag) != r.Flag {
			continue
		}
		for i, e := range r.Episodes {
			if len(e.URL) > 16384 || e.URL == "" {
				continue
			}
			ep := episode{
				ID: rand.Text(), Name: label(e.Name), Flag: r.Flag, Route: route + 1, Number: i + 1,
				film: movie, value: e.URL, index: i, generated: e.GeneratedName, checkpointKey: digestJSON(e.Name, e.URL),
			}
			if ep.Name == "" {
				ep.Name = fmt.Sprintf("第%d集", i+1)
				ep.generated = true
			}
			eps = append(eps, ep)
			if len(eps) == 1000 {
				break
			}
		}
		if len(eps) == 1000 {
			break
		}
	}
	linkRoutes(eps, routes)
	return eps
}

func (c *Catalog) publishDetail(s *session, dev string, movie item, eps []episode, origin, match string) (any, error) {
	if c.Current != nil && !c.Current() {
		return nil, invalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lists[dev] != s || origin != "" && s.episodes[origin].ID == "" {
		return nil, invalid
	}
	s.results[key{movie.Site, movie.ID}] = movie
	s.stopRelay()
	s.episodes = map[string]episode{}
	for _, ep := range eps {
		s.episodes[ep.ID] = ep
	}
	rule := c.Watch.GetSkipRule(movie.Site, movie.ID)
	reply := map[string]any{"title": movie.Title, "episodes": eps, "intro": rule.IntroSec, "outro": rule.OutroSec, "resumeID": ""}
	if match != "" {
		reply["item"], reply["matchID"] = movie, match
	}
	if h, ok := c.Watch.LookupHistory(movie.Site, movie.ID); ok && h.Title == movie.Title {
		reply["resumeID"] = resumeEpisode(eps, h)
		reply["position"], reply["duration"] = int(h.Position/time.Second), int(h.Duration/time.Second)
		reply["finished"] = h.Finished
		reply["quality"] = label(h.Quality)
	}
	return reply, nil
}

func (c *Catalog) play(ctx context.Context, src *Source, client *tvbox.Client, s *session, dev string, chosen episode) (any, error) {
	var streams []stream
	var subs []subtitle
	if src.Site.Type == tvbox.SiteSpider || src.Site.Type == tvbox.SiteT4 {
		b, err := client.PlayerResponse(ctx, src.Site, chosen.Flag, chosen.value)
		streams = directStreams(b)
		var login bool
		subs, login = playerExtras(b)
		if tvbox.NetdiskLine(chosen.Flag) && (errors.Is(err, tvbox.ErrNeedInteraction) || (err != nil && loginPrompt(err.Error())) || (len(streams) == 0 && login)) {
			return map[string]any{"loginRequired": true}, nil
		}
		if err != nil {
			return nil, err
		}
	} else if v, ok := directStream(chosen.value, "", nil); ok {
		streams = []stream{v}
	}
	if len(streams) == 0 || ctx.Err() != nil || (c.Current != nil && !c.Current()) {
		return nil, invalid
	}
	addSiteHeaders(streams, src.Site.Headers)
	c.mu.Lock()
	if ctx.Err() != nil || s.episodes[chosen.ID].ID == "" || c.lists[dev] != s {
		c.mu.Unlock()
		return nil, invalid
	}
	s.playing = chosen
	c.bindStreams(s, streams)
	s.qualities = nil
	for _, v := range streams {
		s.qualities = append(s.qualities, v.Name)
	}
	c.mu.Unlock()
	// Older TV clients read only the first direct URL.
	return map[string]any{"url": streams[0].URL, "streams": streams, "subtitles": subs}, nil
}

// Match the original episode first. Expired signed links require a unique,
// non-generated label, preferring the original route.
func resumeEpisode(eps []episode, h tvbox.HistoryEntry) string {
	var match string
	routePresent := false
	count := 0
	for _, ep := range eps {
		if ep.Flag != h.RouteFlag {
			continue
		}
		routePresent = true
		if h.EpisodeKey != "" && h.EpisodeIdx == ep.index && ep.checkpointKey == h.EpisodeKey {
			return ep.ID
		}
		if !ep.generated && ep.Name == h.EpisodeName {
			match = ep.ID
			count++
		}
	}
	// A removed route may be replaced only by an unambiguous explicit
	// episode. Never guess from the old index on a partial route.
	if !routePresent && h.EpisodeName != "" {
		want := episodeLabel(h.EpisodeName)
		for _, ep := range eps {
			if !ep.generated && want != "" && episodeLabel(ep.Name) == want && !tvbox.NetdiskLine(ep.Flag) {
				match = ep.ID
				count++
			}
		}
	}
	if count == 1 {
		return match
	}
	return ""
}

func digestJSON(parts ...string) string { b, _ := json.Marshal(parts); return digest(string(b)) }

type stream struct {
	Relay   string            `json:"relay,omitempty"`
	Name    string            `json:"name"`
	URL     string            `json:"url"`
	Headers map[string]string `json:"headers,omitempty"`
}

func directOnly(result map[string]any) bool {
	for _, k := range []string{"parse", "jx", "playUrl", "playurl"} {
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
	if json.Unmarshal(b, &result) != nil {
		return nil
	}
	headers, ok := streamHeaders(result, nil)
	if !ok {
		return nil
	}
	if _, ok := result["url"]; !ok {
		result, _ = result["data"].(map[string]any)
		headers, ok = streamHeaders(result, headers)
		if !ok {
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
		row := headers
		switch x := v.(type) {
		case string:
			raw = strings.TrimSpace(x)
			if !strings.Contains(raw, "://") {
				pending = label(raw)
				continue
			}
			name = pending
		case map[string]any:
			if row, ok = streamHeaders(x, headers); ok {
				raw, _ = x["url"].(string)
				name, _ = x["name"].(string)
			}
		}
		pending = ""
		st, ok := directStream(raw, name, row)
		if !ok || seen[st.URL] {
			continue
		}
		seen[st.URL] = true
		out = append(out, st)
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
