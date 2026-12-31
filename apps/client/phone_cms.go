package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

type cmsSite struct {
	Key, Name, API string
	Weight         float64
	Plugin         *phoneSpider
	Parses         []boxParse
}
type boxParse struct {
	Name    string            `json:"name,omitempty"`
	Type    int               `json:"type"`
	URL     string            `json:"url"`
	Flags   []string          `json:"flags,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

var cmsEndpoint = regexp.MustCompile(`(?i)^https://[a-zA-Z0-9.-]+\.[a-zA-Z]{2,}/api(?:\.php)?/provide/vod/?$`)
var cmsKey = regexp.MustCompile(`^[a-zA-Z0-9_-]+(?:\.[a-zA-Z0-9_-]+)*$`)
var cmsID = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
var cmsYear = regexp.MustCompile(`[0-9]{4}`)
var errCMS = errors.New("片源直连不可用")

// Check the actual socket destination after DNS resolution. Never reuse
// GoTube's authenticated transport or follow redirects from a provider.
func publicCMSAddress(address string) bool {
	a, err := netip.ParseAddrPort(address)
	return err == nil && a.Port() == 443 && publicMediaAddress(a)
}
func publicMediaAddress(a netip.AddrPort) bool {
	if !a.IsValid() || (a.Port() != 80 && a.Port() != 443) {
		return false
	}
	ip := a.Addr().Unmap()
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !netip.MustParsePrefix("100.64.0.0/10").Contains(ip) && !netip.MustParsePrefix("198.18.0.0/15").Contains(ip)
}
func newCMSHTTP() *http.Client { return newPublicHTTP(publicCMSAddress) }
func newPublicHTTP(allowed func(string) bool) *http.Client {
	dialer := &net.Dialer{Timeout: 3 * time.Second, Control: func(_, addr string, _ syscall.RawConn) error {
		if !allowed(addr) {
			return errCMS
		}
		return nil
	}}
	return &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: dialer.DialContext, ForceAttemptHTTP2: true, MaxIdleConns: 10, IdleConnTimeout: 30 * time.Second, MaxConnsPerHost: 3, MaxResponseHeaderBytes: 64 << 10}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type cmsValue string

func (v *cmsValue) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		var s string
		if err := json.Unmarshal(b, &s); err != nil {
			return err
		}
		*v = cmsValue(s)
	} else {
		*v = cmsValue(b)
	}
	return nil
}

type cmsLine struct {
	Flag string `xml:"flag,attr"`
	Play string `xml:",chardata"`
}

type cmsAlternative struct{ url, flag string }

type cmsVideo struct {
	routes   []tvbox.PlayRoute
	ID       cmsValue  `json:"vod_id" xml:"id"`
	Title    string    `json:"vod_name" xml:"name"`
	Poster   string    `json:"vod_pic" xml:"pic"`
	Year     cmsValue  `json:"vod_year" xml:"year"`
	Type     string    `json:"type_name" xml:"type"`
	Class    string    `json:"vod_class" xml:"class"`
	Remarks  string    `json:"vod_remarks" xml:"note"`
	Desc     string    `json:"vod_content" xml:"des"`
	Director cmsValue  `json:"vod_director" xml:"director"`
	Actors   cmsValue  `json:"vod_actor" xml:"actor"`
	Area     cmsValue  `json:"vod_area" xml:"area"`
	Douban   cmsValue  `json:"vod_douban_id" xml:"douban"`
	Play     string    `json:"vod_play_url" xml:"-"`
	From     string    `json:"vod_play_from" xml:"-"`
	Lines    []cmsLine `json:"-" xml:"dl>dd"`
}

func cmsMediaURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.User == nil && strings.Contains(u.Hostname(), ".") && !privateHost(u.Hostname()) && isAllowedPlaybackURL(raw)
}

func cmsEpisodeLink(raw string) bool {
	if cmsMediaURL(raw) {
		return true
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "http" && u.User == nil && strings.Contains(u.Hostname(), ".") && !privateHost(u.Hostname())
}

// Only explicit bonus labels should affect selection. A split movie
// ("上", "下") and different seasons with the same episode number count.
var bonusLabel = regexp.MustCompile(`^(?:(?:` + episodeMarker + `|\d{1,3})[\s　:：—–-]*)?[\[【(（]?` +
	`(预告片?|預告片?|花絮|片花|试看|試看|TRAILER|PREVIEW)(?:$|[\s　:：#0-9._\[【(（\]】)）-])`)

func bonusEpisode(title string) bool {
	title = strings.ToUpper(episodeLabelNotation(title))
	return bonusLabel.MatchString(title)
}

type episodeCoverage struct {
	main, total int
	direct      int
}

// Adapted from MyDouyin internal/tvbox/client.go PickDefaultRoute
// (Apache-2.0, third_party/mydouyin/LICENSE). Only break coverage ties.
// Plugin IDs must still pass through playerContent even if they look like URLs.
func directRoutePriority(flag, first string) int {
	raw, _ := splitInlineHeaders(first)
	if !cmsEpisodeLink(raw) || !directVideoLike(raw) {
		return 0
	}
	if strings.Contains(strings.ToLower(flag), "m3u8") {
		return 2
	}
	return 1
}

func lineCoverage(flag string, titles []string) episodeCoverage {
	score := episodeCoverage{total: len(titles)}
	if bonusEpisode(flag) {
		return score
	}
	seen := make(map[string]bool, len(titles))
	for _, title := range titles {
		if key := numberedEpisodeKey(title); key != "" {
			if seen[key] {
				continue
			}
			seen[key] = true
		} else if bonusEpisode(title) {
			continue
		}
		score.main++
	}
	return score
}

func (score episodeCoverage) betterThan(old episodeCoverage) bool {
	if score.main != old.main {
		return score.main > old.main
	}
	if score.main == 0 {
		return score.total > old.total
	}
	if score.total != old.total {
		return score.total < old.total
	}
	return score.direct > old.direct
}

// Display helpers supply positional labels. Invented numbers here would
// collide with real episode labels when a provider mixes named and unnamed
// entries. A completely unnamed list uses the existing slot-only fallback.
func providerTitles(titles []string, flag string) []string {
	// Some providers number trailers like normal episodes. Carry just
	// the recognized category, never the full plugin flag, into the picker.
	if m := bonusLabel.FindStringSubmatch(strings.ToUpper(episodeLabelNotation(flag))); m != nil {
		for i, title := range titles {
			if !bonusEpisode(title) {
				titles[i] = strings.TrimSpace(m[1] + " " + title)
			}
		}
	}
	for _, title := range titles {
		if strings.TrimSpace(title) != "" {
			return titles
		}
	}
	return nil
}

func (v cmsVideo) result(site cmsSite) searchResult {
	id := string(v.ID)
	if !cmsID.MatchString(id) || strings.HasPrefix(id, "tb64_") {
		id = "tb64_" + base64.RawURLEncoding.EncodeToString([]byte(id))
	}
	d := searchResult{ID: id, Title: normalizeSearchQuery(v.Title), TypeName: v.Type, Class: v.Class, Year: cmsYear.FindString(string(v.Year)), Remarks: v.Remarks, Source: site.Key, SourceName: site.Name, Weight: site.Weight, Desc: plainDescription(v.Desc)}
	d.DoubanID, _ = strconv.ParseInt(string(v.Douban), 10, 64)
	d.directors, d.actors, d.area = string(v.Director), string(v.Actors), string(v.Area)
	if cmsMediaURL(v.Poster) {
		d.Poster = v.Poster
	}
	lines := v.routes
	for _, xmlLine := range v.Lines {
		lines = append(lines, tvbox.ManagedRoutes(xmlLine.Flag, xmlLine.Play)...)
	}
	lines = append(lines, tvbox.ManagedRoutes(v.From, v.Play)...)
	var best episodeCoverage
	var selectedFlag string
	var alternatives []searchResult
	for _, line := range lines {
		var urls, titles []string
		for _, ep := range line.Episodes {
			title, link := ep.Name, ep.URL
			if !cmsEpisodeLink(link) {
				continue
			}
			urls = append(urls, link)
			titles = append(titles, title)
		}
		if len(lines) > 1 {
			score := lineCoverage(line.Flag, titles)
			if score.main > 0 {
				score.direct = directRoutePriority(line.Flag, urls[0])
			}
			if score.main > 0 && len(alternatives) < 16 {
				alternatives = append(alternatives, searchResult{Episodes: urls, EpisodeTitles: titles, cmsFlag: line.Flag})
			}
			if !score.betterThan(best) {
				continue
			}
			best = score
		}
		d.Episodes = urls
		d.EpisodeTitles = titles
		selectedFlag = line.Flag
	}
	d.matchCMSBackups(alternatives)
	d.cmsFlag = selectedFlag
	if len(d.cmsBackup) > 0 || len(site.Parses) > 0 {
		d.cmsBackupAPI = site.API
	}
	d.EpisodeTitles = providerTitles(d.EpisodeTitles, selectedFlag)
	return d
}

// Match by unique episode labels, never by playlist position. Backup URLs
// stay local to this detail and are resolved only after a playback failure.
func (d *searchResult) matchCMSBackups(lines []searchResult) {
	if len(lines) == 0 || len(d.Episodes) == 0 || (len(lines) == 1 && &lines[0].Episodes[0] == &d.Episodes[0]) {
		return
	}
	primary := uniqueSpiderLabels(d.EpisodeTitles)
	for _, line := range lines {
		if &line.Episodes[0] == &d.Episodes[0] {
			continue
		}
		for key, j := range uniqueSpiderLabels(line.EpisodeTitles) {
			i, ok := primary[key]
			if !ok || i < 0 || j < 0 || bonusEpisode(d.EpisodeTitles[i]) || bonusEpisode(line.EpisodeTitles[j]) {
				continue
			}
			raw := line.Episodes[j]
			if raw == d.Episodes[i] || len(d.cmsBackup[i]) >= 2 || slices.ContainsFunc(d.cmsBackup[i], func(alt cmsAlternative) bool { return alt.url == raw }) {
				continue
			}
			if d.cmsBackup == nil {
				d.cmsBackup = make(map[int][]cmsAlternative)
			}
			d.cmsBackup[i] = append(d.cmsBackup[i], cmsAlternative{raw, line.cmsFlag})
		}
	}
}

func (c *apiClient) cmsBackupAllowed(item searchResult) bool {
	if !c.directEnabled() || item.cmsBackupAPI == "" {
		return false
	}
	c.direct.mu.Lock()
	defer c.direct.mu.Unlock()
	if c.direct.plan == nil {
		return false
	}
	s := c.direct.plan.site(item.Source)
	return s != nil && s.Plugin == nil && s.API == item.cmsBackupAPI
}

func (c *apiClient) resolveCMSBackup(ctx context.Context, d *searchResult, index int, failed map[string]bool) error {
	remaining := maps.Clone(d.cmsBackup)
	d.cmsBackup = remaining
	for len(remaining[index]) > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		alt := remaining[index][0]
		raw := alt.url
		remaining[index] = remaining[index][1:]
		if failed[androidMediaKey(raw)] {
			continue
		}
		d.setEpisodeMedia(index, raw)
		flag := d.cmsFlag
		d.cmsFlag = alt.flag
		err := c.resolveTVBoxEpisode(ctx, d, index)
		d.cmsFlag = flag
		if err == nil && ctx.Err() == nil {
			media := d.Episodes[index]
			if mediaURLProblem(media, c.base) != "" {
				wrapped, err := c.preparePlayableMedia(ctx, media, nil)
				if err != nil || mediaURLProblem(wrapped, c.base) != "" {
					continue
				}
				d.Episodes[index] = wrapped
			}
			return nil
		}
	}
	return errCMS
}

func managedVideos(rows []tvbox.VodDetail) []cmsVideo {
	items := make([]cmsVideo, 0, len(rows))
	for _, row := range rows {
		v := row.Vod
		if v.Action != "" || v.Folder {
			continue
		}
		items = append(items, cmsVideo{ID: cmsValue(v.ID), Title: v.Title, Poster: v.CoverURL, Year: cmsValue(v.Year), Type: v.TypeName, Class: v.Class, Remarks: v.Remarks, Desc: v.Content, Director: cmsValue(v.Director), Actors: cmsValue(v.Actor), Area: cmsValue(v.Area), Douban: cmsValue(v.DoubanID), routes: row.Routes})
	}
	return items
}

func decodeCMS(data []byte) ([]cmsVideo, int, error) {
	rows, count, err := managedCatalog(data, "")
	return managedVideos(rows), count, err
}

func managedCatalog(data []byte, detailID string) ([]tvbox.VodDetail, int, error) {
	data = bytes.TrimSpace(bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\xef\xbb\xbf")))
	if len(data) == 0 {
		return nil, 0, errCMS
	}
	if rows, count, err := tvbox.DecodeCatalog(data); err == nil {
		return rows, count, nil
	}
	list, count, err := alternateCatalog(data)
	if err != nil && detailID != "" {
		list, err = singleSpiderDetail(data, detailID)
	}
	if err != nil {
		return nil, 0, err
	}
	rows := make([]tvbox.VodDetail, 0, len(list))
	for _, v := range list {
		rows = append(rows, tvbox.VodDetail{Vod: tvbox.Vod{ID: string(v.ID), Title: v.Title, CoverURL: v.Poster, Year: string(v.Year), TypeName: v.Type, Class: v.Class, Remarks: v.Remarks, Content: v.Desc, Director: string(v.Director), Actor: string(v.Actors), Area: string(v.Area), DoubanID: string(v.Douban)}, Routes: tvbox.ManagedRoutes(v.From, v.Play)})
	}
	return rows, count, nil
}

func alternateCatalog(data []byte) ([]cmsVideo, int, error) {
	if data[0] == '<' {
		return nil, 0, errCMS
	}
	var doc struct {
		List  []cmsVideo `json:"list"`
		Pages cmsValue   `json:"pagecount"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.List == nil {
		// Keep the single-pass path for ordinary replies. A malformed row
		// must not discard valid siblings or relax the per-row schema.
		type envelope struct {
			List  json.RawMessage `json:"list"`
			Data  json.RawMessage `json:"data"`
			Pages cmsValue        `json:"pagecount"`
		}
		var outer envelope
		if data[0] == '[' {
			outer.List = data
		} else if json.Unmarshal(data, &outer) != nil {
			return nil, 0, errCMS
		}
		// Unwrap at most one data layer. An explicit list takes priority,
		// including an empty list or an invalid response.
		if outer.List == nil && len(outer.Data) > 0 {
			switch outer.Data[0] {
			case '[':
				outer.List = outer.Data
			case '{':
				var inner envelope
				if json.Unmarshal(outer.Data, &inner) != nil {
					return nil, 0, errCMS
				}
				outer.List = inner.List
				if outer.Pages == "" {
					outer.Pages = inner.Pages
				}
			}
		}
		if len(outer.List) == 0 || outer.List[0] != '[' || !json.Valid(outer.List) {
			return nil, 0, errCMS
		}
		rows := json.NewDecoder(bytes.NewReader(outer.List))
		if _, err := rows.Token(); err != nil {
			return nil, 0, errCMS
		}
		doc.List = []cmsVideo{}
		doc.Pages = outer.Pages
		empty := !rows.More()
		var raw json.RawMessage
		for rows.More() {
			if err := rows.Decode(&raw); err != nil {
				return nil, 0, errCMS
			}
			var row cmsVideo
			if json.Unmarshal(raw, &row) == nil && row.ID != "" && strings.TrimSpace(row.Title) != "" {
				doc.List = append(doc.List, row)
			}
		}
		if !empty && len(doc.List) == 0 {
			return nil, 0, errCMS
		}
	}
	pages, _ := strconv.Atoi(string(doc.Pages))
	return doc.List, pages, nil
}

func (d *directCatalog) fetch(ctx context.Context, site cmsSite, plan *cmsPlan, field, value string) ([]searchResult, error) {
	if !cmsEndpoint.MatchString(site.API) {
		return nil, errCMS
	}
	if field == "ids" && strings.HasPrefix(value, "tb64_") {
		raw, err := base64.RawURLEncoding.DecodeString(value[5:])
		if err != nil {
			return nil, errCMS
		}
		value = string(raw)
	}
	var results []searchResult
	pages := 1
	for page := 1; page <= pages; page++ {
		kind := tvbox.SiteCMSXML
		if strings.HasPrefix(site.Key, "tb_cms_") {
			kind = tvbox.SiteCMSJSON
		}
		rows, count, err := tvbox.Lookup(ctx, tvbox.Site{Key: site.Key, Name: site.Name, Type: kind}, field == "ids", value, page, func(ctx context.Context, params url.Values) ([]tvbox.VodDetail, int, error) {
			if page == 1 && !strings.HasPrefix(site.Key, "tb_") {
				params.Del("pg")
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, site.API+"?"+params.Encode(), nil)
			if err != nil {
				return nil, 0, errCMS
			}
			req.Header.Set("User-Agent", "okhttp/4.12.0")
			res, err := d.http.Do(req)
			if err != nil {
				return nil, 0, errCMS
			}
			if res.StatusCode != 200 {
				res.Body.Close()
				return nil, 0, errCMS
			}
			const limit = 2 << 20
			b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
			res.Body.Close()
			if err != nil || len(b) > limit {
				return nil, 0, errCMS
			}
			return managedCatalog(b, "")
		})
		list := managedVideos(rows)
		if err != nil {
			return nil, err
		}
		if page == 1 && field == "wd" && !strings.HasPrefix(site.Key, "tb_") {
			pages = min(count, plan.Pages, 3)
		}
		for _, v := range list {
			if v.ID == "" || v.Title == "" || field == "ids" && string(v.ID) != value {
				continue
			}
			blocked := false
			for _, word := range plan.Blocked {
				if word != "" && strings.Contains(v.Type, word) {
					blocked = true
					break
				}
			}
			if blocked {
				continue
			}
			item := v.result(site)
			if field == "ids" && len(item.Episodes) == 0 {
				continue
			}
			if field == "wd" && len(item.Episodes) == 0 && !strings.HasPrefix(site.Key, "tb_") && !strings.Contains(site.Key, ".") {
				continue
			}
			results = append(results, item)
		}
	}
	if field == "ids" && len(results) == 0 {
		return nil, errCMS
	}
	return results, nil
}
