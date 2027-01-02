// Adapted from PandaTv official-routes.json v3, 7788dev (MIT).
// See PANDATV-LICENSE.txt. Only the official lines belong to this source.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const ikanHost = "https://www.ikanpp.com"

var ikanID = regexp.MustCompile("^ik[0-9]+$")
var ikanLine = regexp.MustCompile("^official:[a-z0-9_-]{1,24}$")
var ikanYear = regexp.MustCompile("[0-9]{4}")
var ikanNext = regexp.MustCompile(`(?s)^\s*self\.__next_f\.push\((.*)\)\s*;?\s*$`)
var errIkan = errors.New("爱看官方没有返回可用数据，请稍后重试或切换片源")
var errIkanDenied = errors.New("爱看官方拒绝访问，请切换到第三方片源")

type ikanReader struct{ client *http.Client }

func (r ikanReader) request(ctx context.Context, path, referer string, body []byte) ([]byte, error) {
	method := "GET"
	if body != nil {
		method = "POST"
	}
	if !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return nil, errIkan
	}
	req, err := http.NewRequestWithContext(ctx, method, ikanHost+path, bytes.NewReader(body))
	if err != nil {
		return nil, errIkan
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
		req.Header.Set("Accept", "application/json")
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := r.client.Do(req)
	if err != nil {
		return nil, errIkan
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusForbidden || res.StatusCode == http.StatusUnauthorized {
		return nil, errIkanDenied
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, errIkan
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, maxAPIRead+1))
	if err != nil || len(data) > maxAPIRead {
		return nil, errIkan
	}
	return data, nil
}

type ikanRow struct {
	ID   string   `json:"vod_id"`
	Name string   `json:"vod_name"`
	Pic  string   `json:"vod_pic"`
	Year cmsValue `json:"vod_year"`
	Kind string   `json:"type_name"`
	Desc string   `json:"vod_content"`
	From string   `json:"vod_play_from"`
	Play string   `json:"vod_play_url"`
}

func ikanAttr(n *html.Node, key string) string {
	for _, v := range n.Attr {
		if v.Key == key {
			return v.Val
		}
	}
	return ""
}
func ikanImage(src string) string {
	if src == "" {
		return ""
	}
	u, err := url.Parse(src)
	if err != nil {
		return ""
	}
	base, _ := url.Parse(ikanHost + "/")
	addr := base.ResolveReference(u).String()
	if !cmsMediaURL(addr) {
		return ""
	}
	return addr
}
func ikanParseList(data []byte) []ikanRow {
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	var chunks strings.Builder
	var rows []ikanRow
	ids := map[string]int{}
	add := func(row ikanRow) {
		if !ikanID.MatchString(row.ID) || strings.TrimSpace(row.Name) == "" {
			return
		}
		if i, ok := ids[row.ID]; ok {
			if row.Year != "" {
				rows[i].Year = row.Year
			}
			if row.Kind != "" {
				rows[i].Kind = row.Kind
			}
			if rows[i].Pic == "" {
				rows[i].Pic = ikanImage(row.Pic)
			}
			return
		}
		row.Pic = ikanImage(row.Pic)
		ids[row.ID] = len(rows)
		rows = append(rows, row)
	}
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		if n.Data == "script" && n.FirstChild != nil {
			match := ikanNext.FindStringSubmatch(n.FirstChild.Data)
			var fields []json.RawMessage
			var chunk string
			if len(match) == 2 && json.Unmarshal([]byte(match[1]), &fields) == nil && len(fields) > 1 && string(fields[0]) == "1" && json.Unmarshal(fields[1], &chunk) == nil {
				chunks.WriteString(chunk)
			}
		}
		if n.Data != "a" {
			continue
		}
		link, err := url.Parse(ikanAttr(n, "href"))
		if err != nil || !strings.HasPrefix(link.Path, "/title/") {
			continue
		}
		row := ikanRow{ID: strings.TrimPrefix(link.Path, "/title/"), Name: ikanAttr(n, "title")}
		for child := range n.Descendants() {
			if child.Type == html.ElementNode && child.Data == "img" {
				row.Name = firstNonempty(ikanAttr(child, "alt"), row.Name)
				row.Pic = ikanAttr(child, "src")
				break
			}
		}
		if strings.HasPrefix(row.Name, "立即播放《") && strings.HasSuffix(row.Name, "》") {
			row.Name = strings.TrimSuffix(strings.TrimPrefix(row.Name, "立即播放《"), "》")
		}
		add(row)
	}
	// Next.js can split same-name works from different years across script tags.
	for line := range strings.SplitSeq(chunks.String(), "\n") {
		_, part, ok := strings.Cut(line, `"initialResults":`)
		if !ok {
			continue
		}
		var list []ikanRow
		if json.NewDecoder(strings.NewReader(part)).Decode(&list) == nil {
			for _, row := range list {
				add(row)
			}
		}
	}
	return rows
}

type ikanEntry struct{ ID, Line, Path string }

func (e ikanEntry) valid() bool {
	if !ikanID.MatchString(e.ID) || !ikanLine.MatchString(e.Line) || !strings.HasPrefix(e.Path, "/api/play?") {
		return false
	}
	u, err := url.Parse(e.Path)
	if err != nil || u.Fragment != "" {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	return err == nil && len(q["exact"]) == 1 && q.Get("exact") == "1" && len(q["line"]) == 1 && q.Get("line") == e.Line
}
func ikanLabel(s string) string {
	return strings.TrimSpace(strings.NewReplacer("#", " ", "$", " ").Replace(s))
}

func (r ikanReader) detail(ctx context.Context, id string) (ikanRow, error) {
	row := ikanRow{ID: id}
	if !ikanID.MatchString(id) {
		return row, errIkan
	}
	ref := ikanHost + "/title/" + id
	var state struct {
		Pending       bool
		DefaultSeason cmsValue
		Lines         []struct {
			SourceID, SourceName string
			Season               cmsValue
			AdIntro              bool
			Episodes             []struct{ Name, URL string }
		}
	}
	path := "/api/lines?title=" + id
	for i := 0; i < 3; i++ {
		data, err := r.request(ctx, path, ref, nil)
		if err != nil {
			return row, err
		}
		state.Pending = false
		state.Lines = nil
		if json.Unmarshal(data, &state) != nil {
			return row, errIkan
		}
		if !state.Pending {
			break
		}
		path = "/api/lines?title=" + id + "&wait=1"
	}
	if state.Pending {
		return row, errIkan
	}
	season := state.DefaultSeason
	if season == "" && len(state.Lines) > 0 {
		season = state.Lines[0].Season
	}
	var flags, playlists []string
	for _, line := range state.Lines {
		if !ikanLine.MatchString(line.SourceID) || line.AdIntro || season != "" && line.Season != "" && line.Season != season {
			continue
		}
		var eps []string
		for _, ep := range line.Episodes {
			e := ikanEntry{id, line.SourceID, strings.TrimPrefix(ep.URL, ikanHost)}
			if !e.valid() || ikanLabel(ep.Name) == "" {
				continue
			}
			b, _ := json.Marshal(e)
			eps = append(eps, ikanLabel(ep.Name)+"$"+url.QueryEscape(string(b)))
		}
		if len(eps) > 0 {
			flags = append(flags, ikanLabel(firstNonempty(line.SourceName, line.SourceID)))
			playlists = append(playlists, strings.Join(eps, "#"))
		}
		if len(flags) >= 64 {
			break
		}
	}
	row.From = strings.Join(flags, "$$$")
	row.Play = strings.Join(playlists, "$$$")
	// The identity from the search hit remains available if metadata is absent.
	if data, err := r.request(ctx, "/title/"+id, "", nil); err == nil {
		if doc, err := html.Parse(bytes.NewReader(data)); err == nil {
			for n := range doc.Descendants() {
				if n.Type != html.ElementNode || n.FirstChild == nil {
					continue
				}
				if n.Data == "h1" && row.Name == "" {
					row.Name = strings.TrimSpace(n.FirstChild.Data)
				}
				if n.Data == "script" && ikanAttr(n, "type") == "application/ld+json" {
					var meta struct {
						Name, DatePublished, Description string
						Image                            any
						Type                             string `json:"@type"`
					}
					if json.Unmarshal([]byte(n.FirstChild.Data), &meta) == nil && (meta.Type == "Movie" || meta.Type == "TVSeries") {
						row.Name = meta.Name
						row.Year = cmsValue(ikanYear.FindString(meta.DatePublished))
						row.Desc = meta.Description
						if img, ok := meta.Image.(string); ok {
							row.Pic = ikanImage(img)
						}
						break
					}
				}
			}
		}
	}
	return row, nil
}

func (r ikanReader) play(ctx context.Context, input string) (string, error) {
	raw, err := url.QueryUnescape(input)
	var e ikanEntry
	if err != nil || json.Unmarshal([]byte(raw), &e) != nil || !e.valid() {
		return "", errIkan
	}
	ref := ikanHost + "/title/" + e.ID
	// Issue a fresh, isolated site session for each playback. It never reaches the CDN.
	client := *r.client
	client.Jar, _ = cookiejar.New(nil)
	r.client = &client
	body, _ := json.Marshal(map[string]any{"ts": time.Now().UnixMilli(), "wd": false})
	b, err := r.request(ctx, "/__fortress/play-session", ref, body)
	var grant struct{ OK bool }
	if err != nil {
		return "", err
	}
	if json.Unmarshal(b, &grant) != nil || !grant.OK {
		return "", errIkan
	}
	data, err := r.request(ctx, e.Path, ref, nil)
	if err != nil {
		return "", err
	}
	var media struct {
		URL, Line, Error string
		Headers, Header  map[string]string
	}
	if json.Unmarshal(data, &media) != nil || media.Error != "" || media.Line != e.Line || !cmsMediaURL(media.URL) {
		return "", errIkan
	}
	headers := mergeHeaderMaps(media.Header, media.Headers)
	for k := range headers {
		if !strings.EqualFold(k, "Referer") && !strings.EqualFold(k, "User-Agent") && !strings.EqualFold(k, "Origin") {
			delete(headers, k)
		}
	}
	out, _ := json.Marshal(map[string]any{"parse": 0, "url": media.URL, "header": headers})
	return string(out), nil
}

func (r ikanReader) invoke(ctx context.Context, op, value, flag string) (string, error) {
	if op == "play" {
		return r.play(ctx, value)
	}
	if op == "detail" {
		row, err := r.detail(ctx, value)
		if err != nil {
			return "", err
		}
		b, _ := json.Marshal(map[string]any{"list": []ikanRow{row}})
		return string(b), nil
	}
	categories := map[string]string{"movie": "电影", "tv": "剧集", "anime": "动漫", "variety": "综艺"}
	pageText, _, _ := strings.Cut(flag, "\n")
	page, _ := strconv.Atoi(pageText)
	page = max(1, page)
	path := "/"
	switch op {
	case "home", "homeVod":
	case "search":
		path = "/search?q=" + url.QueryEscape(value) + "&page=" + strconv.Itoa(page)
	case "category":
		if categories[value] == "" {
			return "", errIkan
		}
		path = "/" + value + "?page=" + strconv.Itoa(page)
	default:
		return "", errIkan
	}
	data, err := r.request(ctx, path, "", nil)
	if err != nil {
		return "", err
	}
	var classes []map[string]string
	for _, key := range []string{"movie", "tv", "anime", "variety"} {
		classes = append(classes, map[string]string{"type_id": key, "type_name": categories[key]})
	}
	rows := ikanParseList(data)
	pages := page
	if op == "category" && len(rows) > 0 {
		pages++
	}
	b, _ := json.Marshal(map[string]any{"class": classes, "list": rows, "page": page, "pagecount": pages})
	return string(b), nil
}
