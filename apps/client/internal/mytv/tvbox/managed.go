package tvbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/MoeForge/moejs"
)

var errEnvelope = errors.New("alternate TVBox envelope")

// ManagedFetch is bound to one authorized GoTube source. It provides no
// arbitrary URL access to the upstream client or to plugin code.
type ManagedFetch func(context.Context, url.Values) ([]VodDetail, int, error)

func (c *Client) managedResult(ctx context.Context, params url.Values) (*result, error) {
	rows, count, err := c.managed(ctx, params)
	if err != nil {
		return nil, err
	}
	r := &result{pageCount: count, items: make([]Vod, len(rows)), routes: make([][]PlayRoute, len(rows))}
	for i, row := range rows {
		r.items[i] = row.Vod
		r.routes[i] = row.Routes
	}
	return r, nil
}

func Lookup(ctx context.Context, site Site, detail bool, value string, page int, fetch ManagedFetch) ([]VodDetail, int, error) {
	if fetch == nil || (site.Type != SiteCMSJSON && site.Type != SiteCMSXML && site.Type != SiteSpider) {
		return nil, 0, errEnvelope
	}
	c := &Client{managed: fetch}
	if detail {
		row, err := c.Detail(ctx, site, value)
		if err != nil {
			return nil, 0, err
		}
		return []VodDetail{*row}, 1, nil
	}
	result, err := c.Search(ctx, site, value, page)
	if err != nil {
		return nil, 0, err
	}
	rows := make([]VodDetail, len(result.Items))
	for i, v := range result.Items {
		rows[i] = VodDetail{Vod: v, Routes: result.routes[i]}
	}
	return rows, result.PageCount, nil
}

// DecodeCatalog is the client entry for signed-in, already fetched sources.
// Keep the original episode labels, including missing ones, for safe recovery.
func DecodeCatalog(data []byte) ([]VodDetail, int, error) {
	var r *result
	var err error
	if bytes.HasPrefix(data, []byte("<")) {
		if !bytes.Contains(data, []byte("<list")) {
			return nil, 0, errEnvelope
		}
		r, err = parseXMLCatalog(Site{Type: SiteCMSXML}, data, true)
	} else {
		r, err = parseJSONCatalog(Site{Type: SiteCMSJSON}, data, true)
	}
	if err != nil {
		return nil, 0, err
	}
	rows := make([]VodDetail, len(r.items))
	for i, v := range r.items {
		rows[i] = VodDetail{Vod: v, Routes: r.routes[i]}
	}
	return rows, r.pageCount, nil
}

func ParseHeaders(data json.RawMessage) map[string]string { return parseHeaderValue(data) }

// PlaybackAddress is the network-free part of Client.Play. The caller still
// validates the final destination and filters headers before using either.
func PlaybackAddress(raw string) (string, map[string]string) {
	u, h := splitPlayStream(raw, nil)
	return safeMediaURL(u), h
}

// Apply the CDN fix to the selected stream, never to the whole quality list.
func PlaybackHeaders(raw string, headers map[string]string) map[string]string {
	return ucGuestHeaders(raw, headers)
}

// NewLibraryReader uses the host application's restricted public HTTP transport.
// It has no stored account, companion or subscription state.
func NewLibraryReader(api *http.Client) *Client {
	return &Client{api: api, managedSpider: func(context.Context, string, string, string) (string, error) { return "", ErrUnsupportedType3 }}
}

// NewDiscoveryReader uses the app's public HTTPS transport without starting a
// companion, loading cookies, or inheriting any subscription configuration.
func NewDiscoveryReader(api *http.Client) *Client {
	c := NewLibraryReader(api)
	c.doubanBase = "https://movie.douban.com"
	c.tmdbBase = "https://api.themoviedb.org/3"
	c.tmdbImageBase = "https://image.tmdb.org/t/p/w500"
	return c
}

// ManagedSpider binds the upstream catalog operations to one authorized engine.
type ManagedSpider func(ctx context.Context, op, value, flag string) (string, error)

func NewSpiderReader(invoke ManagedSpider) *Client {
	c := NewLibraryReader(nil)
	if invoke != nil {
		c.managedSpider = invoke
	}
	return c
}

func (invoke ManagedSpider) call(ctx context.Context, method string, f map[string]string) ([]byte, error) {
	var op, value, flag string
	switch method {
	case "homeContent":
		op = "home"
	case "homeVideoContent":
		op = "homeVod"
	case "categoryContent":
		op, value, flag = "category", f["tid"], f["pg"]+"\n"+firstNonEmpty(f["extend"], "{}")
	case "searchContent":
		op, value, flag = "search", f["wd"], f["pg"]
	case "detailContent":
		op, value = "detail", f["id"]
	case "playerContent":
		op, value, flag = "play", f["id"], f["flag"]
	case "action":
		op, value = "action", f["action"]
	default:
		return nil, errEnvelope
	}
	data, err := invoke(ctx, op, value, flag)
	return []byte(data), err
}

// PlayerResponse stops before Play's automatic parser and media requests.
func (c *Client) PlayerResponse(ctx context.Context, site Site, flag, epURL string) ([]byte, error) {
	switch site.Type {
	case SiteT4:
		return c.t4Call(ctx, site, url.Values{"play": {epURL}, "flag": {flag}})
	case SiteSpider:
		return c.spiderCall(ctx, site, "playerContent", map[string]string{"flag": flag, "id": epURL})
	}
	return nil, unsupported(site)
}

// Accept the array and single-detail replies used by script modules while
// preserving home classes, filters and opaque IDs in the TVBox decoder.
func normalizeSiteResult(data []byte) []byte {
	data = bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\ufeff"))
	type video struct {
		List json.RawMessage `json:"list"`
		ID   json.RawMessage `json:"vod_id"`
	}
	var envelope struct {
		video
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &envelope) == nil && envelope.List == nil && len(envelope.Data) > 0 {
		var nested video
		if envelope.Data[0] == '[' || json.Unmarshal(envelope.Data, &nested) == nil && (nested.List != nil || nested.ID != nil) {
			data = envelope.Data
			envelope.video = nested
		}
	}
	if len(data) > 0 && data[0] == '[' {
		return append(append([]byte(`{"list":`), data...), '}')
	}
	if envelope.List == nil && envelope.ID != nil {
		return append(append([]byte(`{"list":[`), data...), ']', '}')
	}
	return data
}

// LoadVODSubscription keeps local VOD imports isolated from saved account,
// script and companion state. Inline text never enables local file resolution.
func (c *Client) LoadVODSubscription(ctx context.Context, sub Subscription, depot, inline string, allow func(string) bool, site func(*Site) bool) (*LoadedConfig, error) {
	if allow == nil || site == nil {
		return nil, ErrEmptySubscription
	}
	loader := configLoader{Client: c, vodAllowed: allow, vodSite: site}
	if inline != "" {
		text := strings.TrimSpace(decodeConfigText(inline))
		return loader.parseConfig(ctx, text, "", "", depot, "", 0, false)
	}
	if !isHTTP(sub.URL) || !allow(sub.URL) {
		return nil, ErrEmptySubscription
	}
	return loader.loadConfig(ctx, sub.URL, depot, strings.TrimSpace(sub.UserAgent), 0, false)
}

// LivePolicy separates configuration and playlist URLs from stream URLs.
type LivePolicy struct {
	AllowList    func(string) bool
	AllowChannel func(string) bool
}

// LoadLiveSubscription shares the subscription decoder's depot selection and
// fallback without activating sites, spiders or saved playback rules.
func (c *Client) LoadLiveSubscription(ctx context.Context, sub Subscription, depotURL string, policy LivePolicy) (*LoadedConfig, error) {
	endpoint := strings.TrimSpace(sub.URL)
	if !isHTTP(endpoint) || policy.AllowList == nil || policy.AllowChannel == nil || !policy.AllowList(endpoint) {
		return nil, ErrNotSubscription
	}
	return configLoader{Client: c, live: &policy}.loadConfig(ctx, endpoint, depotURL, strings.TrimSpace(sub.UserAgent), 0, false)
}

func (c configLoader) parseLiveConfig(ctx context.Context, text, base, depotURL, customUA string, depth int) (*LoadedConfig, error) {
	var defaults map[string]string
	if customUA != "" {
		defaults = map[string]string{"User-Agent": customUA}
	}
	var sources []LiveSource
	if strings.HasPrefix(text, "{") {
		var cfg struct {
			URLs, StoreHouse []rawDepot
			Sites, Lives     []json.RawMessage
		}
		if err := json.Unmarshal([]byte(stripJSONComments(text)), &cfg); err != nil {
			return nil, err
		}
		if entries := append(cfg.URLs, cfg.StoreHouse...); len(entries) > 0 && len(cfg.Sites) == 0 {
			return c.loadDepots(ctx, entries, base, depotURL, customUA, depth, false)
		}
		sources = parseLives(cfg.Lives, base, false, defaults)
	} else {
		sources = []LiveSource{{Channels: parsePlaylist(text, defaults, false), Headers: defaults, Remote: true}}
	}
	// Reject unusable leaves while the parent can still try another depot.
	// External playlists remain lazy until the user selects one.
	usable := sources[:0]
	for _, src := range sources {
		if src.URL != "" {
			if c.live.AllowList(src.URL) {
				usable = append(usable, src)
			}
			continue
		}
		for _, ch := range src.Channels {
			if slices.ContainsFunc(ch.URLs, c.live.AllowChannel) {
				usable = append(usable, src)
				break
			}
		}
	}
	if len(usable) == 0 {
		return nil, ErrNotSubscription
	}
	return &LoadedConfig{SourceURL: base, Lives: usable}, nil
}

// Keep subtitle lookups on the caller's restricted transport. This entry
// never loads profile credentials or starts a companion.
func ManagedSubtitles(ctx context.Context, client *http.Client, q OnlineSubQuery) ([]SubtitleTrack, error) {
	if client == nil || client.Transport == nil || q.WyzieKey != "" || q.TMDBKey != "" {
		return nil, errEnvelope
	}
	return (&Client{api: client}).SearchOnlineSubtitles(ctx, q)
}

// DecodeBrowse uses Home's category filters with the authorized transport.
func DecodeBrowse(data []byte) ([]Category, []VodDetail, int, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	var r *result
	var err error
	if bytes.HasPrefix(data, []byte("<")) {
		r, err = parseXMLCatalog(Site{Type: SiteCMSXML}, data, false)
	} else {
		r, err = parseJSONCatalog(Site{Type: SiteCMSJSON}, data, false)
	}
	if err != nil {
		return nil, nil, 0, err
	}
	for i, cat := range r.classes {
		r.classes[i].Filters = r.filters[cat.ID]
	}
	rows := make([]VodDetail, len(r.items))
	for i, v := range r.items {
		rows[i].Vod = v
	}
	return r.classes, rows, r.pageCount, nil
}

// The application streams large URL arrays separately and applies its own
// strict parse/jx and header policy before any URL reaches a player.
func PlaybackMetadata(data []byte) (*PlayResult, error) {
	return parsePlayerResponse(Site{}, data, true)
}

// LibraryNameLess keeps system-picked folders in the same order as remote libraries.
func LibraryNameLess(a, b string) bool { return naturalLess(a, b) }

// ManagedJS runs a reviewed module with the caller's scoped HTTP client.
// The compiled module and ENV/local state belong to exactly one subscription
// entry in one signed-in session. No profile, local files or desktop RPC.
type ManagedJS struct {
	engine *jsSpiders
	site   Site
}

func CompileManagedJS(site Site, source string) (*ManagedJS, error) {
	m, err := moejs.Compile(site.API, source)
	if err != nil {
		return nil, err
	}
	site.LocalDir = ""
	return &ManagedJS{site: site, engine: &jsSpiders{
		pinned: true, modules: map[string]*moejs.Module{site.API: m}, stored: map[string]map[string]string{},
	}}, nil
}

func (m *ManagedJS) Invoke(ctx context.Context, client *http.Client, op, value, flag string) (string, error) {
	var method string
	fields := map[string]string{"id": value, "flag": flag}
	switch op {
	case "home":
		method, fields["filter"] = "homeContent", "true"
	case "homeVod":
		method = "homeVideoContent"
	case "category":
		method, fields["tid"], fields["filter"] = "categoryContent", value, "true"
		fields["pg"], fields["extend"], _ = strings.Cut(flag, "\n")
	case "search":
		method = "searchContent"
		fields["wd"], fields["pg"] = value, flag
	case "detail":
		method = "detailContent"
	case "play":
		method = "playerContent"
	case "action":
		method, fields["action"] = "action", value
	default:
		return "", errors.New("unsupported spider method")
	}
	ctx, cancel := context.WithTimeout(ctx, jsCallTimeout)
	defer cancel()
	return m.engine.run(ctx, client, m.site, jsCalls(method, fields))
}

// Expose the upstream comparison for GoTube's year- and type-aware groups.
func TitleRank(key, q string) int { return titleRank(key, q) }

// LocalEngine has no external engine URL, cookie bridge or installer.
type LocalEngine struct{ client *Client }

func OpenLocalEngine(dir string) *LocalEngine {
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	l, c := NewManagedEngine(dir)
	status := c.CompanionStatus()
	if !status.Installed || status.JavaPath == "" {
		return nil
	}
	return l
}

// NewManagedEngine binds management and playback to the same local process,
// including the first launch after installation.
func NewManagedEngine(dir string) (*LocalEngine, *Client) {
	c := New(Config{})
	c.localEngineOnly = true
	c.companionHTTP().CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.ConfigureCompanion(dir, "", "")
	return &LocalEngine{client: c}, c
}
func (l *LocalEngine) Close() error { return l.client.Close() }

// ResolveControl is only used for the result of an approved local JAR.
// Unknown ports, remote hosts and other applications never get the query.
func (l *LocalEngine) ResolveControl(ctx context.Context, raw string) (string, map[string]string, error) {
	control, _ := splitPlayStream(raw, nil)
	if !isDwnzControlURL(control) {
		return raw, nil, nil
	}
	u, err := url.Parse(control)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || len(control) > 16384 {
		return "", nil, errEnvelope
	}
	m := l.client.companion()
	m.mu.Lock()
	p := m.proc
	if p == nil || p.cmd == nil || p.cmd.Process == nil || !isCompanionMediaHost(p, u.Host) {
		m.mu.Unlock()
		return "", nil, errEnvelope
	}
	p.inflight++
	m.mu.Unlock()
	defer m.release(p)
	client := engineControlHTTP(p.cmd.Process.Pid)
	if client == nil {
		return "", nil, errEnvelope
	}
	u.Host = "127.0.0.1:" + u.Port()
	return (&Client{media: client}).fetchDwnzControl(ctx, u.String(), nil)
}

func (l *LocalEngine) Invoke(ctx context.Context, site Site, op, value, flag string) (string, error) {
	var method string
	f := map[string]string{}
	switch op {
	case "search":
		method = "searchContent"
		f["wd"], f["quick"], f["pg"] = value, "false", firstNonEmpty(flag, "1")
	case "home":
		method, f["filter"] = "homeContent", "true"
	case "homeVod":
		method = "homeVideoContent"
	case "category":
		method, f["tid"], f["filter"] = "categoryContent", value, "true"
		f["pg"], f["extend"], _ = strings.Cut(flag, "\n")
	case "detail":
		method, f["id"] = "detailContent", value
	case "play":
		method, f["id"], f["flag"] = "playerContent", value, flag
	case "action":
		method, f["action"] = "action", value
	default:
		return "", errEnvelope
	}
	jar := strings.HasPrefix(site.API, "csp_") && engineAsset(site.Jar)
	drpy := site.Jar == "" && engineAsset(site.API) && strings.HasSuffix(site.API, "/drpy2.js") &&
		site.Ext == strings.TrimSuffix(site.API, "drpy2.js")+"rule.js"
	if site.Type != SiteSpider || !(jar || drpy) {
		return "", errEnvelope
	}
	reply, err := l.client.spiderCall(ctx, site, method, f)
	if err != nil || len(reply) == 0 || len(reply) > 192<<10 {
		return "", errEnvelope
	}
	return string(reply), nil
}

func engineAsset(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && u.Hostname() == "127.0.0.1" && u.Port() != "" &&
		u.User == nil && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
}
