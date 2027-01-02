package main

import (
	"context"
	"errors"
	"net/url"
	"reflect"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

var errVODPlugin = errors.New("当前账号或设备没有匹配的插件授权，请核对站点标识、插件地址和初始化参数")
var errVODChanged = errors.New("插件授权已变更，请重新打开站点")
var errVODParse = errors.New("未获得可播放的 HTTPS 地址，请检查 JSON 解析器或切换线路")

func vodScript(raw string) bool {
	l := strings.ToLower(raw)
	return strings.HasSuffix(l, ".js") || strings.HasSuffix(l, ".mjs")
}

// Normalize descriptors once, before choosing a depot. A global spider JAR
// doesn't turn a script into a Java site. DRPY uses only the referenced rule.
func prepareVODSite(s *tvbox.Site) bool {
	s.LocalDir = ""
	s.Headers = mergeHeaderMaps(nil, s.Headers)
	if !strings.HasPrefix(s.PlayURL, "json:") || !validVODParser(strings.TrimPrefix(s.PlayURL, "json:")) {
		s.PlayURL = ""
	}
	switch s.Type {
	case tvbox.SiteCMSJSON, tvbox.SiteCMSXML:
		s.Ext, s.Jar = "", ""
		return allowedVOD(s.API)
	case tvbox.SiteT4:
		return allowedVOD(s.API) && len(s.Ext) <= 64<<10
	case tvbox.SiteSpider:
		s.Headers, s.PlayURL = nil, ""
		if len(s.Key) > 1024 || len(s.Ext) > 16384 {
			return false
		}
		s.API, _, _ = strings.Cut(s.API, ";")
		s.Jar, _, _ = strings.Cut(s.Jar, ";")
		if vodScript(s.API) {
			s.Jar = ""
			if vodEngine(*s) == "drpy" {
				// Pasted configs may refer to a relative interpreter. It is never fetched.
				if strings.Contains(s.API, ":") && !allowedVOD(s.API) {
					return false
				}
				s.Ext, _, _ = strings.Cut(s.Ext, ";")
				return vodScript(s.Ext) && allowedVOD(s.Ext)
			}
			return allowedVOD(s.API)
		}
		return allowedVOD(s.Jar) && spiderClass.MatchString(vodClass(s.API))
	}
	return false
}

func vodClass(api string) string {
	return strings.TrimPrefix(strings.TrimPrefix(api, "csp_"), "com.github.catvod.spider.")
}
func vodEngine(s tvbox.Site) string {
	if !vodScript(s.API) {
		return ""
	}
	l := strings.ToLower(s.API)
	if strings.Contains(l, "drpy") || strings.HasSuffix(l, "dr2.js") || strings.HasSuffix(l, "dr2.min.js") {
		return "drpy"
	}
	return "js"
}
func vodSiteLabel(s tvbox.Site) string {
	if engine := vodEngine(s); s.Type == tvbox.SiteSpider && engine != "" {
		return strings.ToUpper(engine)
	}
	return s.TypeLabel()
}

func matchesVODPlugin(site tvbox.Site, plugin *phoneSpider) bool {
	if plugin == nil || plugin.SiteKey != site.Key || plugin.Engine != vodEngine(site) {
		return false
	}
	switch plugin.Engine {
	case "drpy":
		return plugin.Jar == site.Ext && plugin.Ext == ""
	case "js":
		return plugin.Jar == site.API && plugin.Ext == site.Ext
	default:
		return plugin.Jar == site.Jar && plugin.Spider == vodClass(site.API) && plugin.Ext == site.Ext
	}
}

// Android subscriptions carry their own JAR descriptor. Keep the instance
// local to this login and site, independent of server plan refreshes.
func (c *apiClient) localJarReader(q *vodPage) (*tvbox.Client, error) {
	s := q.site
	if !prepareVODSite(&s) || s.Jar == "" || vodEngine(s) != "" || len(s.Jar) > 4096 {
		return nil, errVODPlugin
	}
	d := c.direct
	plugin := phoneSpider{Jar: s.Jar, Spider: vodClass(s.API), SiteKey: s.Key, Ext: s.Ext, Hosts: []string{}, localJar: true}
	key := "local/" + phoneKey(d.localJarSession, plugin)
	if q.grant != nil && q.grant.Key != key {
		return nil, errVODChanged
	}
	q.grant = &cmsSite{Key: key, Plugin: &plugin}
	return tvbox.NewSpiderReader(func(ctx context.Context, op, value, flag string) (string, error) {
		if len(value) > 8192 || len(flag) > 512 {
			return "", errSpider
		}
		slots := d.spiderSlots
		if foregroundSpider(ctx, op) {
			slots = d.spiderPlayback
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case slots <- struct{}{}:
		}
		defer func() { <-slots }()
		if ctx.Err() != nil || !c.directEnabled() {
			return "", errVODChanged
		}
		ctx = context.WithValue(ctx, spiderSessionKey{}, key)
		result, err := d.runSpider(ctx, plugin, op, value, flag)
		if !c.directEnabled() {
			return "", errVODChanged
		}
		if dst, ok := ctx.Value(spiderMediaKey{}).(*string); ok && *dst != "" {
			if err != nil || ctx.Err() != nil || op != "play" || !c.bindSpiderMedia(nil, *dst) {
				*dst = ""
			}
		}
		return result, err
	}), nil
}

// Bind the whole page to one account source. Re-check on every operation so
// detail and episode IDs cannot cross into a different plugin after refresh.
func (p vodProfile) reader(ctx context.Context, q *vodPage) (*tvbox.Client, error) {
	if q.site.Type == tvbox.SiteSpider && q.site.API == pandaIkanAPI && q.site.Key == "ikanpp-official" {
		return tvbox.NewSpiderReader(ikanReader{p.http}.invoke), nil
	}
	if q.site.Type != tvbox.SiteSpider {
		return p.siteReader(q.site), nil
	}
	c := p.api
	if c != nil && c.directEnabled() && c.direct.localJarSession != 0 && vodEngine(q.site) == "" {
		return c.localJarReader(q)
	}
	if c == nil || !c.spiderEnabled() {
		return nil, errVODPlugin
	}
	plan := c.directPlan(ctx)
	if plan == nil {
		return nil, errVODPlugin
	}
	var source *cmsSite
	for i := range plan.Sources {
		s := &plan.Sources[i]
		if !matchesVODPlugin(q.site, s.Plugin) || !c.inPlaybackScope(s.Key, false) {
			continue
		}
		if q.grant != nil && s.Key != q.grant.Key {
			continue
		}
		if source != nil {
			return nil, errVODPlugin
		}
		source = s
	}
	if source == nil {
		return nil, errVODPlugin
	}
	if q.grant != nil && q.grant.cacheIdentity() != source.cacheIdentity() {
		return nil, errVODChanged
	}
	q.grant = source
	return tvbox.NewSpiderReader(func(ctx context.Context, op, value, flag string) (string, error) {
		result, err := c.direct.invokeSpider(ctx, plan, *source, op, value, flag)
		c.direct.mu.Lock()
		current := c.direct.plan == plan
		c.direct.mu.Unlock()
		if !current || !c.spiderEnabled() {
			return "", errVODChanged
		}
		if dst, ok := ctx.Value(spiderMediaKey{}).(*string); ok && *dst != "" {
			if err != nil || ctx.Err() != nil || op != "play" || !c.bindSpiderMedia(plan, *dst) {
				*dst = ""
			}
		}
		return result, err
	}), nil
}

func validVODParser(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 4096 && u.Fragment == "" && validParseEndpoint(raw) && spiderDomain.MatchString(strings.ToLower(u.Hostname()))
}

func (p vodProfile) resolveEpisode(ctx context.Context, cfg *tvbox.LoadedConfig, q vodPage, detailID, flag string, ep tvbox.Episode, base string) (*libraryPlayback, error) {
	r, err := p.episodeResolver(ctx, cfg, q, detailID, flag, ep)
	if err != nil {
		return nil, err
	}
	return r.next(ctx, p, base, map[string]bool{})
}

// Keep the untried qualities and parsers for this episode only. A player
// failure can then advance without calling playerContent a second time.
type vodResolver struct {
	spiderStream   string // issued by the native host for this resolution only
	danmaku        string
	download       bool
	preferred      string
	choices        []streamQuality
	selected       string
	subs           []tvSubtitle
	share          driveShare
	page           vodPage
	ep             tvbox.Episode
	input          string
	headers        map[string]string
	reply          playbackReply
	parsers        []boxParse
	directFallback string
}

func (p vodProfile) episodeResolver(ctx context.Context, cfg *tvbox.LoadedConfig, q vodPage, detailID, flag string, ep tvbox.Episode) (*vodResolver, error) {
	site := q.site
	headers := site.Headers
	reply := playbackReply{urls: []string{ep.URL}, playURL: site.PlayURL}
	var stream string
	var rules []boxParse
	if site.Type == tvbox.SiteSpider || site.Type == tvbox.SiteT4 {
		_, inline := splitInlineHeaders(ep.URL)
		headers = mergeHeaderMaps(headers, inline)
		reader, err := p.reader(ctx, &q)
		if err != nil {
			return nil, err
		}
		ctx = context.WithValue(ctx, spiderDetailIDKey{}, detailID)
		if q.grant != nil && q.grant.Plugin != nil && q.grant.Plugin.Engine == "" {
			ctx = context.WithValue(ctx, spiderMediaKey{}, &stream)
		}
		data, err := reader.PlayerResponse(ctx, site, flag, ep.URL)
		if err != nil {
			return nil, vodRequestError(err, errVODParse)
		}
		var ok bool
		reply, ok = decodePlayback(data)
		if stream != "" && registeredRelay(stream) {
			// Keep usable direct qualities ahead of the plugin's stream. A
			// loopback route must never be passed to external JSON parsers.
			if !ok || reply.needsParse {
				reply.urls = nil
			}
			reply.urls = append(reply.urls, stream)
			reply.needsParse = false
		} else if !ok {
			return nil, errVODParse
		} else {
			stream = ""
		}
		if reply.playURL == "" {
			reply.playURL = site.PlayURL
		}
	}
	if q.grant != nil && (q.grant.Plugin == nil || !q.grant.Plugin.localJar) {
		// Never pass signed plugin results to a parser injected by a local feed.
		rules = q.grant.Parses
	} else {
		for _, r := range cfg.Parses {
			rules = append(rules, boxParse(r))
		}
	}
	r := &vodResolver{page: q, ep: ep, headers: headers, reply: reply, subs: reply.subs, danmaku: reply.danmaku, spiderStream: stream}
	r.rememberShare(reply)
	clean, extra := playbackAddress(reply.urls[0])
	// T4 and playerContent explicitly indicate when the returned URL needs
	// parsing. A signed media endpoint may have no filename extension.
	cms := site.Type == tvbox.SiteCMSJSON || site.Type == tvbox.SiteCMSXML
	direct := tvbox.IsDirectMediaURL(clean) || directVideoLike(clean)
	parse := reply.needsParse
	if cms {
		parse = strings.HasPrefix(reply.playURL, "json:") || !direct && pickBoxParse(rules, flag, "") != nil
	}
	if !parse {
		return r, nil
	}
	if _, share := parseDriveShare(clean); share {
		// Never submit an extraction code to a generic parser or play a web page.
		r.reply = playbackReply{}
		return r, nil
	}
	if !cmsMediaURL(clean) && !cmsID.MatchString(clean) {
		return nil, errVODParse
	}
	r.input, r.reply = clean, playbackReply{}
	r.headers = mergeHeaderMaps(mergeHeaderMaps(headers, reply.headers), extra)
	// As in MyDouyin's tvResolve, a failed JSON parser need not strand a
	// directly playable episode. Never fall back to a web page or JX result.
	if direct && cmsMediaURL(clean) && (cms || reply.allowDirectFallback) {
		r.directFallback = clean
	}
	r.parsers = playbackParsers(rules, flag, reply.playURL)
	return r, nil
}

func playbackParsers(rules []boxParse, flag, playURL string) []boxParse {
	var parsers []boxParse
	seen := map[string]bool{}
	add := func(rule *boxParse) {
		if rule == nil || !validVODParser(rule.URL) {
			return
		}
		// Deduplicate equivalent parameter templates before expanding the input.
		endpoint := parserRequestURL(rule.URL, "{url}")
		if seen[endpoint] || !validParseEndpoint(endpoint) {
			return
		}
		seen[endpoint] = true
		parsers = append(parsers, *rule)
	}
	add(pickBoxParse(nil, flag, playURL))
	for i := range rules {
		add(pickBoxParse(rules[i:i+1], flag, ""))
	}
	return parsers
}

func (r *vodResolver) rememberShare(reply playbackReply) {
	if r.share.link == "" {
		r.share, _ = reply.shareError().(driveShare)
	}
}

func (r *vodResolver) checkGrant(ctx context.Context, p vodProfile) error {
	if r.page.grant != nil {
		old := r.page.grant
		if _, err := p.reader(ctx, &r.page); err != nil {
			return err
		}
		if !reflect.DeepEqual(old.Parses, r.page.grant.Parses) {
			return errVODChanged
		}
	}
	return nil
}

func (r *vodResolver) candidate(ctx context.Context, api *apiClient, raw, base string) (*libraryPlayback, error) {
	if raw != "" && raw == r.spiderStream && !r.download && r.page.grant != nil && registeredRelay(raw) {
		return &libraryPlayback{media: raw, title: r.ep.Name, tracks: r.subs, danmaku: r.danmaku}, nil
	}
	ep, site := r.ep, r.page.site
	ep.URL, site.Headers = r.reply.stream(raw, r.headers)
	if r.download {
		return vodMedia(site, ep, base)
	}
	v, err := api.vodEpisode(ctx, site, ep, base)
	if err != nil {
		return nil, err
	}
	v.tracks = r.reply.subs
	v.danmaku = firstNonempty(r.reply.danmaku, r.danmaku)
	if len(v.tracks) == 0 {
		v.tracks = r.subs
	}
	return v, nil
}

func (r *vodResolver) selectQuality(ctx context.Context, p vodProfile, raw, base string) (*libraryPlayback, error) {
	for _, q := range r.choices {
		if q.URL == raw {
			if err := r.checkGrant(ctx, p); err != nil {
				return nil, err
			}
			return r.candidate(ctx, p.api, raw, base)
		}
	}
	return nil, errVODParse
}

func (r *vodResolver) markSelected(raw string, seen map[string]bool) {
	clean, _ := playbackAddress(raw)
	seen[androidMediaKey(clean)] = true
	r.selected = raw
}

func (r *vodResolver) next(ctx context.Context, p vodProfile, base string, seen map[string]bool) (*libraryPlayback, error) {
	if err := r.checkGrant(ctx, p); err != nil {
		return nil, err
	}
	for ctx.Err() == nil {
		if len(r.reply.urls) == 0 && len(r.parsers) == 0 && r.directFallback != "" {
			r.reply = playbackReply{urls: []string{r.directFallback}}
			r.directFallback, r.choices = "", nil
		}
		if len(r.reply.urls) == 0 {
			if len(r.parsers) == 0 {
				return nil, errVODParse
			}
			rule := r.parsers[0]
			r.parsers = r.parsers[1:]
			data, err := fetchJSONParse(ctx, p.http, parserRequestURL(rule.URL, r.input), rule.Headers)
			if err != nil {
				continue
			}
			reply, ok := decodePlayback(data)
			r.rememberShare(reply)
			if !ok || reply.needsParse {
				continue
			}
			r.reply = reply
			r.choices = nil
		}
		if r.choices == nil {
			for _, raw := range r.reply.urls {
				clean, _ := playbackAddress(raw)
				if _, share := parseDriveShare(clean); !share && (cmsMediaURL(clean) || !r.download && raw != "" && raw == r.spiderStream) && platformMediaURLProblem(clean, base) == "" {
					r.choices = append(r.choices, streamQuality{Name: r.reply.labels[raw], URL: raw})
				}
			}
			r.preferQuality()
		}
		raw := r.reply.urls[0]
		r.reply.urls = r.reply.urls[1:]
		clean, _ := playbackAddress(raw)
		key := androidMediaKey(clean)
		if _, share := parseDriveShare(clean); share || seen[key] {
			continue
		}
		if v, err := r.candidate(ctx, p.api, raw, base); err == nil && ctx.Err() == nil {
			r.markSelected(raw, seen)
			return v, nil
		}
	}
	return nil, ctx.Err()
}

func vodRequestError(err, fallback error) error {
	var issue spiderIssue
	if errors.As(err, &issue) || errors.Is(err, errVODChanged) || errors.Is(err, errIkanDenied) || errors.Is(err, errIkan) {
		return err
	}
	return fallback
}
