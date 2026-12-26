package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	doubanHeadStart = 900 * time.Millisecond
	doubanUserAgent = "GoTube/1.0 Android"
	doubanOrigin    = "https://movie.douban.com"
)

var (
	doubanSubjectID = regexp.MustCompile(`^[0-9]{1,20}$`)
	errDoubanData   = errors.New("豆瓣返回的数据不可用")
)

// All public requests use the credential-free, no-redirect client. Request
// paths are built locally; neither site configuration nor cards supply hosts.
func (d *directCatalog) doubanJSON(ctx context.Context, path string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://m.douban.com/rexxar/api/v2/"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", doubanUserAgent)
	req.Header.Set("Origin", doubanOrigin)
	req.Header.Set("Referer", doubanOrigin+"/")
	res, err := d.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errDoubanData
	}
	const limit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(body) > limit {
		return errDoubanData
	}
	return json.Unmarshal(body, dest)
}

// Give each family a separate backoff so a bad recommendation response
// doesn't disable direct subject details. Only the site request carries auth.
func doubanFetch[T any](ctx context.Context, c *apiClient, family string, direct, site func(context.Context) (T, error)) (T, error) {
	if !c.directEnabled() {
		return site(ctx)
	}
	d := c.direct
	d.mu.Lock()
	cooling := time.Now().Before(d.doubanRetry[family])
	d.mu.Unlock()
	if cooling {
		return site(ctx)
	}
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type reply struct {
		value T
		err   error
		local bool
	}
	results := make(chan reply, 2)
	go func() { v, err := direct(ctx); results <- reply{v, err, true} }()
	timer := time.NewTimer(doubanHeadStart)
	defer timer.Stop()
	started := false
	fallback := func() {
		if started || ctx.Err() != nil {
			return
		}
		started = true
		go func() { v, err := site(ctx); results <- reply{v, err, false} }()
	}
	var siteErr error
	for received := 0; received < 2; {
		select {
		case <-ctx.Done():
			return zero, ctx.Err()
		case <-timer.C:
			fallback()
		case r := <-results:
			if err := ctx.Err(); err != nil {
				return zero, err
			}
			received++
			if r.err == nil {
				return r.value, nil
			}
			if r.local {
				d.mu.Lock()
				if d.doubanRetry == nil {
					d.doubanRetry = make(map[string]time.Time)
				}
				d.doubanRetry[family] = time.Now().Add(time.Minute)
				d.mu.Unlock()
				fallback()
			} else {
				siteErr = r.err
			}
		}
	}
	return zero, siteErr
}

func (c *apiClient) subjectInfo(ctx context.Context, id string) (doubanInfo, error) {
	site := func(ctx context.Context) (doubanInfo, error) {
		data, err := requestJSON[doubanInfo](ctx, c, "/api/douban/detail?id="+url.QueryEscape(id))
		if err == nil && strings.TrimSpace(data.Title) == "" {
			err = errDoubanData
		}
		return data, err
	}
	if !doubanSubjectID.MatchString(id) {
		return site(ctx)
	}
	return doubanFetch(ctx, c, "detail", func(ctx context.Context) (doubanInfo, error) {
		var data struct {
			ID cmsValue
			doubanInfo
		}
		if err := c.direct.doubanJSON(ctx, "subject/"+id, &data); err != nil {
			return doubanInfo{}, err
		}
		if string(data.ID) != id || strings.TrimSpace(data.Title) == "" {
			return doubanInfo{}, errDoubanData
		}
		return data.doubanInfo, nil
	}, site)
}

// Match /api/douban/recommends, including the distinction between a missing
// category (null) and an explicit "all" selection (empty string).
func doubanRecommendParams(q url.Values) url.Values {
	value := func(k string) string {
		v := q.Get(k)
		if v == "all" {
			return ""
		}
		return v
	}
	category, format, region := value("category"), value("format"), value("region")
	selected := map[string]any{"类型": nil}
	if q.Has("category") {
		selected["类型"] = category
	}
	if format != "" {
		selected["形式"] = format
	}
	if region != "" {
		selected["地区"] = region
	}
	categories, _ := json.Marshal(selected)
	var tags []string
	for _, v := range []string{firstNonempty(category, format), value("label"), region, value("year"), value("platform")} {
		if v != "" {
			tags = append(tags, v)
		}
	}
	p := url.Values{
		"refresh": {"0"}, "start": {q.Get("start")}, "count": {q.Get("limit")},
		"selected_categories": {string(categories)}, "uncollect": {"false"},
		"score_range": {"0,10"}, "tags": {strings.Join(tags, ",")},
	}
	if sort := q.Get("sort"); sort != "" && sort != "T" {
		p.Set("sort", sort)
	}
	return p
}

type doubanPage struct {
	Items []struct {
		ID, Year    cmsValue
		Type, Title string
		Subtitle    string `json:"card_subtitle"`
		Pic         struct{ Normal, Large string }
		Rating      struct{ Value float64 }
	}
}

func (c *apiClient) doubanList(ctx context.Context, q url.Values, hot bool) ([]recommendation, error) {
	family := "recommends"
	if hot {
		family = "categories"
	}
	site := func(ctx context.Context) ([]recommendation, error) {
		result, err := requestJSON[struct{ List []recommendation }](ctx, c, "/api/douban/"+family+"?"+q.Encode())
		if err == nil && result.List == nil {
			err = errDoubanData
		}
		return result.List, err
	}
	kind := q.Get("kind")
	if kind != "tv" && kind != "movie" {
		return site(ctx)
	}
	return doubanFetch(ctx, c, family, func(ctx context.Context) ([]recommendation, error) {
		var path string
		if hot {
			params := url.Values{}
			for _, k := range []string{"start", "limit", "category", "type"} {
				params.Set(k, q.Get(k))
			}
			path = "subject/recent_hot/" + kind + "?" + params.Encode()
		} else {
			path = kind + "/recommend?" + doubanRecommendParams(q).Encode()
		}
		var data doubanPage
		if err := c.direct.doubanJSON(ctx, path, &data); err != nil {
			return nil, err
		}
		if data.Items == nil {
			return nil, errDoubanData
		}
		list := make([]recommendation, 0, len(data.Items))
		for _, v := range data.Items {
			if !hot && v.Type != "movie" && v.Type != "tv" {
				continue
			}
			if !doubanSubjectID.MatchString(string(v.ID)) || strings.TrimSpace(v.Title) == "" {
				continue
			}
			item := recommendation{ID: string(v.ID), Title: v.Title, Year: string(v.Year), Poster: firstNonempty(v.Pic.Normal, v.Pic.Large)}
			if hot {
				item.Year = cmsYear.FindString(v.Subtitle)
			}
			if v.Rating.Value > 0 {
				item.Rate = strconv.FormatFloat(v.Rating.Value, 'f', 1, 64)
			}
			list = append(list, item)
		}
		if len(list) == 0 && (len(data.Items) > 0 || hot && q.Get("start") == "0") {
			return nil, errDoubanData
		}
		return list, nil
	}, site)
}
