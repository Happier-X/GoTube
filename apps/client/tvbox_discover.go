// Adapted from MyDouyin ce63a428cf4f app/tv_state.go (Apache-2.0).
// See internal/mytv/NOTICE.
package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
)

type discoverSecrets interface {
	Get(string) ([]byte, error)
	Set(string, []byte, ...mygo.SecretOptions) error
	Delete(string) error
}

// Store the selected provider with the secret so an explicit switch to Douban
// can retain a key without copying it to the settings or subscription files.
type discoverConfig struct {
	key    string
	douban bool
}

func (c discoverConfig) activeKey() string {
	if c.douban {
		return ""
	}
	return c.key
}
func (c discoverConfig) source() string {
	if c.activeKey() == "" {
		return "豆瓣"
	}
	return "TMDB"
}
func discoverSecretName(dir string) string { return "tvbox-tmdb-" + filepath.Base(dir) }
func loadDiscoverConfig(store discoverSecrets, dir string) (discoverConfig, error) {
	value, err := store.Get(discoverSecretName(dir))
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return discoverConfig{}, nil
	}
	if err != nil {
		return discoverConfig{}, err
	}
	key, off := strings.CutPrefix(string(value), "douban\n")
	return discoverConfig{key: key, douban: off}, nil
}
func (c discoverConfig) save(store discoverSecrets, dir string) error {
	name := discoverSecretName(dir)
	if c.key == "" {
		err := store.Delete(name)
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return nil
		}
		return err
	}
	value := c.key
	if c.douban {
		value = "douban\n" + value
	}
	return store.Set(name, []byte(value))
}

// Block HTTP fallback even for a v3 key in the query string. Never forward
// redirects or any GoTube account headers to a discovery provider.
type discoverTransport struct{ base http.RoundTripper }

func (tr discoverTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	u := r.URL
	if r.Method != "GET" || u.Scheme != "https" || u.User != nil || u.Host != r.Host || r.Response != nil || r.Header.Get("Cookie") != "" {
		return nil, errCMS
	}
	switch u.Host {
	case "movie.douban.com":
		if r.Header.Get("Authorization") != "" || u.Query().Has("api_key") || (u.Path != "/j/search_subjects" && u.Path != "/j/subject_suggest") {
			return nil, errCMS
		}
	case "api.themoviedb.org":
		if !strings.HasPrefix(u.Path, "/3/") {
			return nil, errCMS
		}
	default:
		return nil, errCMS
	}
	return tr.base.RoundTrip(r)
}
func discoveryReader(hc *http.Client) *tvbox.Client {
	client := *hc
	client.Transport = discoverTransport{hc.Transport}
	client.Jar = nil
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return tvbox.NewDiscoveryReader(&client)
}

func testDiscoverKey(ctx context.Context, hc *http.Client, key string) (string, error) {
	if len(key) > mygo.MaxSecretSize-len("douban\n") || strings.ContainsAny(key, " \t\r\n") {
		return "", errors.New("请检查 TMDB 密钥的长度和格式")
	}
	kind, err := discoveryReader(hc).TestTMDBKey(ctx, key)
	if err != nil {
		// Transport errors may include the full URL. Never show them in the UI.
		return "", errors.New("验证失败，请检查 TMDB v3 密钥或 v4 读取令牌及网络连接")
	}
	return kind, nil
}

type discoverQuery struct{ category, mood string }
type discoverPage struct {
	number   int
	items    []tvbox.DiscoverItem
	more     bool
	fallback bool
}

func (q discoverQuery) fetch(ctx context.Context, reader *tvbox.Client, page int, key string) (discoverPage, error) {
	out := discoverPage{number: page}
	var err error
	if q.mood == "" {
		out.items, out.more, err = reader.Discover(ctx, q.category, page, key)
	} else {
		out.items, err = reader.SearchDiscover(ctx, q.mood, key)
	}
	if ctx.Err() != nil {
		return discoverPage{}, ctx.Err()
	}
	if err != nil {
		return discoverPage{}, errors.New("暂时无法读取片单，请稍后重试")
	}
	out.fallback = key != "" && len(out.items) > 0 && out.items[0].Source == "douban"
	return out, nil
}

// Ranking is local and only applies to page one. Later pages preserve the
// provider's order and exclude anything already on screen.
func (p *discoverPage) prepare(watch *tvbox.Store, searches []string, seen map[string]bool) {
	if watch != nil {
		p.items = tvbox.RankDiscoverItems(p.items, watch.History(), watch.Favorites(), searches)
	}
	keep := p.items[:0]
	for _, item := range p.items {
		item.Title = normalizeSearchQuery(item.Title)
		id := item.Source + "/" + strconv.FormatBool(item.IsTV) + "/" + firstNonempty(item.ID, item.Title)
		if seen[id] || item.Title == "" || len(item.Title) > 512 {
			continue
		}
		seen[id] = true
		u, err := url.Parse(item.CoverURL)
		if err != nil || !allowedVOD(item.CoverURL) || !(u.Host == "image.tmdb.org" || strings.HasSuffix(u.Host, ".doubanio.com") || strings.HasSuffix(u.Host, ".douban.com")) {
			item.CoverURL = ""
		}
		keep = append(keep, item)
	}
	p.items = keep
	p.more = p.more && len(keep) > 0
}

func discoverHintKey(title string, tv bool) string {
	clean, season, _ := tvbox.ParseVodTitle(title)
	return tvbox.NormalizeTitle(firstNonempty(clean, title)) + "/" + strconv.FormatBool(tv || season > 0)
}
func (n *vodNavigation) rememberPick(it tvbox.DiscoverItem) {
	if it.Source != "tmdb" || it.ID == "" {
		return
	}
	if n.hints == nil || len(n.hints) >= 64 {
		n.hints = map[string]tvbox.DiscoverItem{}
	}
	n.hints[discoverHintKey(it.Title, it.IsTV)] = it
}
func (n *vodNavigation) discoverHint(d *vodFilm) (tvbox.DiscoverItem, bool) {
	if len(n.hints) == 0 {
		return tvbox.DiscoverItem{}, false
	}
	title, _, year, tv := d.lookupTitle()
	item, ok := n.hints[discoverHintKey(title, tv)]
	if !tv && len(year) >= 4 && len(item.Year) >= 4 {
		a, e1 := strconv.Atoi(year[:4])
		b, e2 := strconv.Atoi(item.Year[:4])
		if e1 == nil && e2 == nil && (a-b > 1 || b-a > 1) {
			return tvbox.DiscoverItem{}, false
		}
	}
	return item, ok
}
