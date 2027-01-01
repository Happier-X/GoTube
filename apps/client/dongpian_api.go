// Native adapter for MyDouyin b832a7eb's Dongpian 0.1.8 data model.
// Apache-2.0, see internal/mytv/NOTICE. Only caller-authorized API keys are used.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

const dpOrigin = "https://www.dongpian.ai"

var errDPResponse = errors.New("懂片帝返回的数据不可用")
var errDPAuth = errors.New("懂片帝拒绝访问，请检查 API 授权或当前线路权限")
var errDPSignature = errors.New("懂片帝签名未通过，请检查系统时间，或在授权设置中更新 API 密钥")
var errDPTemporary = errors.New("懂片帝暂时不可用，请稍后重试")
var errDPNetwork = errors.New("无法连接懂片帝，请检查网络")

type dpClient struct {
	api, assets *http.Client
	key         string
}

func newDPClient(key string) *dpClient {
	h := newCMSHTTP()
	h.Timeout = 20 * time.Second
	h.Jar, _ = cookiejar.New(nil)
	return &dpClient{api: h, assets: newCMSHTTP(), key: strings.TrimSpace(key)}
}

// API and CDN requests never share a cookie jar or signing headers.
func (c *dpClient) read(ctx context.Context, raw string, body any, asset bool, limit int64) ([]byte, error) {
	data, err := c.readOnce(ctx, raw, body, asset, limit)
	// Only replay an idempotent API read. Rebuild the signature and nonce.
	if !asset && body == nil && (err == errDPTemporary || err == errDPNetwork) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(350 * time.Millisecond):
			return c.readOnce(ctx, raw, nil, false, limit)
		}
	}
	return data, err
}

func (c *dpClient) readOnce(ctx context.Context, raw string, body any, asset bool, limit int64) ([]byte, error) {
	if !cmsMediaURL(raw) {
		return nil, errDPResponse
	}
	method := http.MethodGet
	var b []byte
	if body != nil {
		method = http.MethodPost
		var err error
		b, err = json.Marshal(body)
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, raw, bytes.NewReader(b))
	if err != nil {
		return nil, errDPResponse
	}
	client := c.assets
	if !asset {
		if !strings.HasPrefix(raw, dpOrigin+"/v1/") || !libraryPath(req.URL.Path) {
			return nil, errDPResponse
		}
		client = c.api
		req.Header.Set("Accept", "application/json")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if c.key != "" {
			var nonce [16]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return nil, err
			}
			ts, n := strconv.FormatInt(time.Now().UnixMilli(), 10), hex.EncodeToString(nonce[:])
			mac := hmac.New(sha256.New, []byte(c.key))
			fmt.Fprintf(mac, "%s\n%s\n%s\n%s", method, req.URL.RequestURI(), ts, n)
			req.Header.Set("X-AI-Movie-Site-Host", req.URL.Host)
			req.Header.Set("X-AI-Movie-Timestamp", ts)
			req.Header.Set("X-AI-Movie-Nonce", n)
			req.Header.Set("X-AI-Movie-Signature", hex.EncodeToString(mac.Sum(nil)))
			req.Header.Set("X-AI-Movie-Client-Name", "GoTube")
			req.Header.Set("X-AI-Movie-Protocol-Version", "2026-07-05.library-v2.playback-v1")
		}
	}
	res, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errDPNetwork
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		var failure struct{ Error struct{ Code string } }
		if !asset && json.NewDecoder(io.LimitReader(res.Body, 8192)).Decode(&failure) == nil &&
			failure.Error.Code == "invalid_request_signature" {
			return nil, errDPSignature
		}
		return nil, errDPAuth
	}
	if res.StatusCode == 502 || res.StatusCode == 503 || res.StatusCode == 504 {
		return nil, errDPTemporary
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("懂片帝请求失败（HTTP %d）", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, errDPResponse
	}
	return data, nil
}
func (c *dpClient) call(ctx context.Context, path string, body, out any) error {
	data, err := c.read(ctx, dpOrigin+"/v1/"+path, body, false, 12<<20)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, out) != nil {
		return errDPResponse
	}
	return nil
}
func (c *dpClient) cover(ctx context.Context, raw string) ([]byte, error) {
	return c.read(ctx, raw, nil, true, 5<<20)
}

type dpCard struct {
	ID, Title, Remarks, Description, Area string
	Year, Score                           cmsValue
	Actors, Genres                        []string
	Variant                               string `json:"variant_id"`
	Selected                              string `json:"selected_variant_id"`
	Default                               string `json:"default_variant_id"`
	Poster                                string `json:"poster_url"`
	Kind                                  string `json:"content_kind"`
}

func (v dpCard) vod() tvbox.Vod {
	return tvbox.Vod{ID: firstNonempty(v.Variant, v.Selected, v.Default, v.ID), SiteKey: "dongpian", SiteName: "懂片帝", Title: v.Title, Remarks: v.Remarks, Score: string(v.Score), Year: string(v.Year), Content: v.Description, Area: v.Area, Actor: strings.Join(v.Actors, " / "), Class: strings.Join(v.Genres, ","), CoverURL: v.Poster, TypeName: v.Kind}
}
func (c *dpClient) browse(ctx context.Context, keyword, channel, cursor string) ([]tvbox.Vod, string, error) {
	type pagination struct {
		More *bool  `json:"has_more"`
		Next string `json:"next_cursor"`
	}
	type group struct {
		Cards, Items []dpCard
		Groups       map[string]struct{ Preview, Cards []dpCard }
	}
	var res struct {
		pagination
		Pagination, Meta pagination
		Sections, Days   []group
		Cards            []dpCard
		Items            []struct {
			dpCard
			Card *dpCard
		}
	}
	params := url.Values{}
	path := "browse/catalog"
	keyword = strings.TrimSpace(keyword)
	if keyword != "" {
		channel = ""
	}
	page, _ := strconv.Atoi(cursor)
	page = max(page, 1)
	switch channel {
	case "home":
		path = "feed/home"
		params.Set("scope", "public")
		params.Set("sections", "6")
		params.Set("cards", "12")
		params.Set("mode", "preview")
		if cursor != "" {
			params.Set("mode", "page")
			params.Set("cursor", cursor)
		}
	case "short":
		path = "short-drama/feed"
		params.Set("sort", "latest")
		params.Set("limit", "24")
		if cursor != "" {
			params.Set("cursor", cursor)
		}
	case "calendar":
		path = "watch-calendar"
	default:
		params.Set("page", strconv.Itoa(page))
		params.Set("limit", "24")
		if keyword != "" {
			params.Set("q", keyword)
			params.Set("query_mode", "fast_v3")
			params.Set("search_fields", "all")
		} else {
			params.Set("kind", channel)
		}
	}
	if len(params) > 0 {
		path += "?" + params.Encode()
	}
	if err := c.call(ctx, path, nil, &res); err != nil {
		return nil, "", err
	}
	// An empty object or an error envelope with HTTP 200 must not
	// validate a replacement key. An explicitly empty feed is valid.
	if channel == "home" && res.Sections == nil && res.Cards == nil && res.Items == nil {
		return nil, "", errDPResponse
	}
	var items []tvbox.Vod
	seen := map[string]bool{}
	add := func(cards ...dpCard) {
		for _, card := range cards {
			v := card.vod()
			if v.ID != "" && v.Title != "" && !seen[v.ID] {
				seen[v.ID] = true
				items = append(items, v)
			}
		}
	}
	for _, s := range append(res.Sections, res.Days...) {
		add(s.Cards...)
		add(s.Items...)
		for _, k := range []string{"series", "anime", "variety", "movie", "short_drama"} {
			add(s.Groups[k].Preview...)
			add(s.Groups[k].Cards...)
		}
	}
	add(res.Cards...)
	for _, v := range res.Items {
		if v.Card != nil {
			add(*v.Card)
		} else {
			add(v.dpCard)
		}
	}
	next := firstNonempty(res.Next, res.Meta.Next)
	more := res.More
	if res.Pagination.More != nil {
		more = res.Pagination.More
	}
	if more != nil && !*more {
		next = ""
	} else if more != nil && strings.HasPrefix(path, "browse/") {
		next = strconv.Itoa(page + 1)
	}
	if next == cursor {
		next = ""
	}
	return items, next, nil
}

func (c *dpClient) detail(ctx context.Context, id string) (*tvbox.VodDetail, error) {
	prefix := "catalog/" + url.PathEscape(id) + "/"
	var info struct {
		dpCard
		Card *dpCard
	}
	if err := c.call(ctx, prefix+"detail", nil, &info); err != nil {
		return nil, err
	}
	v := info.vod()
	if info.Card != nil {
		v = info.Card.vod()
		v.Content = firstNonempty(info.Description, v.Content)
	}
	v.ID = id
	var episodes []tvbox.Episode
	seen := map[string]bool{}
	for offset := 0; offset < 2000; {
		var page struct {
			Episodes []struct {
				ID, Token, Title string
				Number           cmsValue
				Locked           bool
			}
			Pagination struct {
				More  *bool `json:"has_more"`
				Total int   `json:"total_count"`
			} `json:"episode_pagination"`
		}
		if err := c.call(ctx, prefix+"episodes?fallback=default&limit=48&offset="+strconv.Itoa(offset), nil, &page); err != nil {
			return nil, err
		}
		before := len(episodes)
		for i, e := range page.Episodes {
			if e.Locked || e.Token == "" || seen[e.Token] {
				continue
			}
			seen[e.Token] = true
			n := firstNonempty(string(e.Number), strconv.Itoa(offset+i+1))
			episodes = append(episodes, tvbox.Episode{URL: e.Token, Index: offset + i, Name: firstNonempty(e.Title, "第"+n+"集")})
		}
		offset += len(page.Episodes)
		more := offset < page.Pagination.Total
		if page.Pagination.More != nil {
			more = *page.Pagination.More
		}
		if !more || len(page.Episodes) == 0 || (before == len(episodes) && before > 0) {
			break
		}
	}
	if len(episodes) == 0 {
		return nil, errors.New("懂片帝暂无可播放的分集")
	}
	d := &tvbox.VodDetail{Vod: v}
	for _, r := range dpRoutes {
		d.Routes = append(d.Routes, tvbox.PlayRoute{Flag: r.name, Episodes: episodes})
	}
	return d, nil
}
