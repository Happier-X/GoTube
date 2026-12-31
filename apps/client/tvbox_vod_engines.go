package main

import (
	"context"
	"errors"
	"net/url"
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

// Bind the whole page to one account source. Re-check on every operation so
// detail and episode IDs cannot cross into a different plugin after refresh.
func (p vodProfile) reader(ctx context.Context, q *vodPage) (*tvbox.Client, error) {
	if q.site.Type != tvbox.SiteSpider {
		return p.siteReader(q.site), nil
	}
	c := p.api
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
		return result, err
	}), nil
}

func validVODParser(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 4096 && u.Fragment == "" && validParseEndpoint(raw) && spiderDomain.MatchString(strings.ToLower(u.Hostname()))
}

func (p vodProfile) resolveEpisode(ctx context.Context, cfg *tvbox.LoadedConfig, q vodPage, detailID, flag string, ep tvbox.Episode, base string) (*libraryPlayback, error) {
	site := q.site
	raw, inline := splitInlineHeaders(ep.URL)
	headers := mergeHeaderMaps(site.Headers, inline)
	reply := playbackReply{urls: []string{raw}, playURL: site.PlayURL}
	var rules []boxParse
	if site.Type == tvbox.SiteSpider || site.Type == tvbox.SiteT4 {
		reader, err := p.reader(ctx, &q)
		if err != nil {
			return nil, err
		}
		ctx = context.WithValue(ctx, spiderDetailIDKey{}, detailID)
		data, err := reader.PlayerResponse(ctx, site, flag, ep.URL)
		if err != nil {
			return nil, vodRequestError(err, errVODParse)
		}
		var ok bool
		reply, ok = decodePlayback(data)
		if !ok {
			return nil, errVODParse
		}
		if reply.playURL == "" {
			reply.playURL = site.PlayURL
		}
	}
	if q.grant != nil {
		// Never pass signed plugin results to a parser injected by a local feed.
		rules = q.grant.Parses
	} else {
		for _, r := range cfg.Parses {
			rules = append(rules, boxParse(r))
		}
	}
	rule := pickBoxParse(rules, flag, reply.playURL)
	clean, extra := splitInlineHeaders(reply.urls[0])
	// T4 and playerContent explicitly indicate when the returned URL needs
	// parsing. A signed media endpoint may have no filename extension.
	cmsPage := (site.Type == tvbox.SiteCMSJSON || site.Type == tvbox.SiteCMSXML) && !directVideoLike(clean)
	parse := reply.needsParse || strings.HasPrefix(reply.playURL, "json:") || (cmsPage && rule != nil)
	if parse {
		if _, share := parseDriveShare(clean); share || (!cmsMediaURL(clean) && !cmsID.MatchString(clean)) || rule == nil || !validVODParser(rule.URL) {
			return nil, errVODParse
		}
		endpoint := parserRequestURL(rule.URL, clean)
		if !validParseEndpoint(endpoint) {
			return nil, errVODParse
		}
		data, err := fetchJSONParse(ctx, p.http, endpoint, rule.Headers)
		if err != nil {
			return nil, errVODParse
		}
		headers = mergeHeaderMaps(mergeHeaderMaps(headers, reply.headers), extra)
		var ok bool
		reply, ok = decodePlayback(data)
		if !ok || reply.needsParse {
			return nil, errVODParse
		}
	}
	site.Headers = mergeHeaderMaps(headers, reply.headers)
	for _, candidate := range reply.urls {
		clean, _ := splitInlineHeaders(candidate)
		if _, share := parseDriveShare(clean); share {
			continue
		}
		ep.URL = candidate
		if v, err := vodEpisode(ctx, site, ep, base); err == nil {
			return v, nil
		}
	}
	return nil, errVODParse
}

func vodRequestError(err, fallback error) error {
	var issue spiderIssue
	if errors.As(err, &issue) || errors.Is(err, errVODChanged) {
		return err
	}
	return fallback
}
