package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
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

type cmsVideo struct {
	ID       cmsValue `json:"vod_id" xml:"id"`
	Title    string   `json:"vod_name" xml:"name"`
	Poster   string   `json:"vod_pic" xml:"pic"`
	Year     cmsValue `json:"vod_year" xml:"year"`
	Type     string   `json:"type_name" xml:"type"`
	Class    string   `json:"vod_class" xml:"class"`
	Remarks  string   `json:"vod_remarks" xml:"note"`
	Desc     string   `json:"vod_content" xml:"des"`
	Director cmsValue `json:"vod_director" xml:"director"`
	Actors   cmsValue `json:"vod_actor" xml:"actor"`
	Area     cmsValue `json:"vod_area" xml:"area"`
	Douban   cmsValue `json:"vod_douban_id" xml:"douban"`
	Play     string   `json:"vod_play_url" xml:"-"`
	From     string   `json:"vod_play_from" xml:"-"`
	Lines    []string `json:"-" xml:"dl>dd"`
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
	for _, line := range append(v.Lines, strings.Split(v.Play, "$$$")...) {
		var urls, titles []string
		for part := range strings.SplitSeq(line, "#") {
			title, link, ok := strings.Cut(part, "$")
			if !ok {
				link = part
				title = ""
			}
			link = strings.TrimSpace(link)
			if !cmsEpisodeLink(link) {
				continue
			}
			if title == "" {
				title = strconv.Itoa(len(urls) + 1)
			}
			urls = append(urls, link)
			titles = append(titles, title)
		}
		if len(urls) > len(d.Episodes) {
			d.Episodes = urls
			d.EpisodeTitles = titles
		}
	}
	return d
}

func decodeCMS(data []byte) ([]cmsVideo, int, error) {
	if strings.HasPrefix(strings.TrimSpace(string(data)), "<") {
		var doc struct {
			List *struct {
				Pages int        `xml:"pagecount,attr"`
				Items []cmsVideo `xml:"video"`
			} `xml:"list"`
		}
		if err := xml.Unmarshal(data, &doc); err != nil || doc.List == nil {
			return nil, 0, errCMS
		}
		return doc.List.Items, doc.List.Pages, nil
	}
	var doc struct {
		List  []cmsVideo `json:"list"`
		Pages cmsValue   `json:"pagecount"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.List == nil {
		// Keep the single-pass path for ordinary replies. A malformed row
		// must not discard valid siblings or relax the per-row schema.
		var envelope struct {
			List  json.RawMessage `json:"list"`
			Pages cmsValue        `json:"pagecount"`
		}
		if json.Unmarshal(data, &envelope) != nil || len(envelope.List) == 0 || envelope.List[0] != '[' {
			return nil, 0, errCMS
		}
		rows := json.NewDecoder(bytes.NewReader(envelope.List))
		if _, err := rows.Token(); err != nil {
			return nil, 0, errCMS
		}
		doc.List = nil
		doc.Pages = envelope.Pages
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
		if len(doc.List) == 0 {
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
		params := url.Values{"ac": {"videolist"}, field: {value}}
		if page > 1 {
			params.Set("pg", strconv.Itoa(page))
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, site.API+"?"+params.Encode(), nil)
		if err != nil {
			return nil, errCMS
		}
		req.Header.Set("User-Agent", "okhttp/4.12.0")
		res, err := d.http.Do(req)
		if err != nil {
			return nil, errCMS
		}
		if res.StatusCode != 200 {
			res.Body.Close()
			return nil, errCMS
		}
		const limit = 2 << 20
		b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		res.Body.Close()
		if err != nil || len(b) > limit {
			return nil, errCMS
		}
		list, count, err := decodeCMS(b)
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
