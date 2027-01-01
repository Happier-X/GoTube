package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Speak the MyDouyin Web gateway contract. The plugin and its provider
// credentials stay at the gateway. A quality ID is never a playback URL.
const dpSiteKey = "dongpian"
const dpModePath = "/api/v1/modes/dongpian/"

type dpClient struct {
	origin           string
	http             *http.Client
	auth             sync.Mutex
	password, cookie string
	routes           sync.Map // plugin manifest route name -> route ID
}

var errDPResponse = errors.New("懂片帝服务响应无效，请检查 MyDouyin Web 地址和版本")

func newDPClient(origin, password string) (*dpClient, error) {
	origin = strings.TrimSpace(origin)
	u, err := url.Parse(origin)
	if err != nil || !allowedVOD(origin) || (u.Path != "" && u.Path != "/") || u.RawPath != "" || strings.Contains(origin, "#") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("请填写 MyDouyin Web 公网 HTTPS 根地址")
	}
	h := newCMSHTTP()
	h.Timeout = 45 * time.Second
	return &dpClient{origin: "https://" + strings.ToLower(u.Host), http: h, password: password}, nil
}

// Only accept local paths returned by the gateway's rewriteResponse. Do not
// resolve scheme-relative references or follow a server supplied redirect.
func (c *dpClient) endpoint(raw, expected string) string {
	u, err := url.Parse(raw)
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" || u.RawPath != "" || strings.ContainsAny(u.Path, "\\%") || path.Clean(u.Path) != u.Path || (u.IsAbs() && u.Scheme+"://"+u.Host != c.origin) || (!u.IsAbs() && u.Host != "") {
		return ""
	}
	if expected == "/media/" {
		if !strings.HasPrefix(u.Path, expected) {
			return ""
		}
	} else if u.Path != expected {
		return ""
	}
	return c.origin + u.RequestURI()
}

func (c *dpClient) request(ctx context.Context, method, endpoint string, body any, cookie string) (*http.Response, error) {
	var encoded []byte
	if body != nil {
		var err error
		if encoded, err = json.Marshal(body); err != nil {
			return nil, errDPResponse
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(encoded))
	if err != nil || req.URL.User != nil || req.URL.Scheme+"://"+req.URL.Host != c.origin {
		return nil, errDPResponse
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	res, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接懂片帝服务")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		res.Body.Close()
		if res.StatusCode == 401 || res.StatusCode == 403 {
			return nil, errors.New("请检查 MyDouyin Web 访问口令并重新连接")
		}
		return nil, fmt.Errorf("懂片帝请求失败（HTTP %d）", res.StatusCode)
	}
	return res, nil
}

func (c *dpClient) session(ctx context.Context) (string, error) {
	c.auth.Lock()
	defer c.auth.Unlock()
	if c.password == "" {
		return c.cookie, nil
	}
	res, err := c.request(ctx, http.MethodPost, c.origin+"/login", map[string]string{"password": c.password}, "")
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	for _, cookie := range res.Cookies() {
		if cookie.Name == "mydouyin_web" && cookie.Value != "" && cookie.MaxAge >= 0 {
			c.cookie, c.password = cookie.Name+"="+cookie.Value, ""
			return c.cookie, nil
		}
	}
	return "", errDPResponse
}

func (c *dpClient) read(ctx context.Context, method, endpoint string, body any, limit int64) ([]byte, error) {
	if endpoint == "" {
		return nil, errDPResponse
	}
	cookie, err := c.session(ctx)
	if err != nil {
		return nil, err
	}
	res, err := c.request(ctx, method, endpoint, body, cookie)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || int64(len(b)) > limit {
		return nil, errDPResponse
	}
	return b, nil
}

func (c *dpClient) call(ctx context.Context, route string, body, out any) error {
	method := http.MethodGet
	if body != nil {
		method = http.MethodPost
	}
	b, err := c.read(ctx, method, c.origin+route, body, 32<<20)
	if err != nil {
		return err
	}
	if json.Unmarshal(b, out) != nil {
		return errDPResponse
	}
	return nil
}

type dpCard struct {
	ID, Title, Cover, Badge, Subtitle, Score string
	Extra                                    struct{ ContentKind string }
}

func (c *dpClient) vod(card dpCard) tvbox.Vod {
	return tvbox.Vod{ID: card.ID, SiteKey: dpSiteKey, SiteName: "懂片帝", Title: card.Title, Remarks: firstNonempty(card.Badge, card.Subtitle), Score: card.Score, TypeName: card.Extra.ContentKind, CoverURL: c.endpoint(card.Cover, "/api/v1/image")}
}

func (c *dpClient) cover(ctx context.Context, raw string) ([]byte, error) {
	return c.read(ctx, http.MethodGet, c.endpoint(raw, "/api/v1/image"), nil, 8<<20)
}

func (c *dpClient) browse(ctx context.Context, keyword, channel, cursor string) ([]tvbox.Vod, string, error) {
	type group struct {
		Items                     []dpCard
		NextCursor, Error, Source string
	}
	var page struct {
		Hero              *dpCard
		Shelves, Sections []group
		Items             []dpCard
		HasMore           bool
		NextCursor        string
	}
	params := url.Values{"cursor": {cursor}}
	route := dpModePath + "feed"
	if keyword = strings.TrimSpace(keyword); keyword != "" {
		params.Set("mode", dpSiteKey)
		params.Set("q", keyword)
		route = "/api/v1/search"
	} else {
		params.Set("channel", firstNonempty(channel, "home"))
	}
	if err := c.call(ctx, route+"?"+params.Encode(), nil, &page); err != nil {
		return nil, "", err
	}
	var items []tvbox.Vod
	seen := map[string]bool{}
	add := func(cards []dpCard) {
		for _, card := range cards {
			if card.ID != "" && card.Title != "" && !seen[card.ID] {
				items = append(items, c.vod(card))
				seen[card.ID] = true
			}
		}
	}
	var next string
	if keyword != "" {
		failed := false
		for _, section := range page.Sections {
			if section.Source != "" && section.Source != dpSiteKey {
				continue
			}
			failed = failed || section.Error != ""
			add(section.Items)
			next = firstNonempty(next, section.NextCursor)
		}
		if failed && len(items) == 0 {
			return nil, "", errors.New("懂片帝搜索失败，请稍后重试")
		}
	} else {
		if page.Hero != nil {
			add([]dpCard{*page.Hero})
		}
		for _, s := range page.Shelves {
			add(s.Items)
		}
		add(page.Items)
		if page.HasMore {
			next = page.NextCursor
		}
	}
	if next == cursor {
		next = ""
	}
	return items, next, nil
}

func (c *dpClient) detail(ctx context.Context, id string) (*tvbox.VodDetail, error) {
	var res struct {
		Card                    dpCard
		Description, Year, Area string
		Actors, Tags            []string
		Routes                  []struct {
			ID, Name string
			Episodes []struct {
				ID, Title string
				Index     int
				Locked    bool
			}
		}
	}
	if err := c.call(ctx, dpModePath+"detail?id="+url.QueryEscape(id), nil, &res); err != nil {
		return nil, err
	}
	v := c.vod(res.Card)
	v.ID = id
	v.Year, v.Area, v.Actor, v.Content, v.Class = res.Year, res.Area, strings.Join(res.Actors, " / "), res.Description, strings.Join(res.Tags, ",")
	d := &tvbox.VodDetail{Vod: v}
	for _, route := range res.Routes {
		if route.ID == "" {
			continue
		}
		r := tvbox.PlayRoute{Flag: firstNonempty(route.Name, route.ID)}
		for _, ep := range route.Episodes {
			if ep.Locked || ep.ID == "" {
				continue
			}
			r.Episodes = append(r.Episodes, tvbox.Episode{URL: ep.ID, Name: firstNonempty(ep.Title, fmt.Sprintf("第%d集", ep.Index+1)), Index: ep.Index})
		}
		if len(r.Episodes) > 0 {
			c.routes.Store(r.Flag, route.ID)
			d.Routes = append(d.Routes, r)
		}
	}
	if len(d.Routes) == 0 {
		return nil, errors.New("懂片帝暂无可播放的分集")
	}
	return d, nil
}

type dpStream struct {
	URL, Selected, Danmaku, Route, SessionID, StreamType string
	DurationSec                                          int
	Qualities                                            []streamQuality
	Routes                                               []string
	Headers                                              map[string]string
}

func (c *dpClient) play(ctx context.Context, id, flag string, ep tvbox.Episode, index int, quality string) (*dpStream, error) {
	routeID, ok := c.routes.Load(flag)
	if !ok || ep.URL == "" || id == "" || index < 0 {
		return nil, errors.New("请重新打开懂片帝详情并选择分集")
	}
	body := map[string]any{"source": dpSiteKey, "id": id, "routeId": routeID, "episodeId": ep.URL, "episodeIndex": index, "quality": quality}
	var res struct {
		SessionID, StreamURL, StreamType string
		DurationSec                      int
		Qualities                        []struct {
			ID, Label string
			Active    bool
		}
		Routes []struct {
			ID, Name string
			Active   bool
		}
		Danmaku struct {
			Supported bool
			Endpoint  string
		}
	}
	if err := c.call(ctx, "/api/v1/play", body, &res); err != nil {
		return nil, err
	}
	stream := &dpStream{SessionID: res.SessionID, URL: c.endpoint(res.StreamURL, "/media/"), StreamType: res.StreamType, DurationSec: res.DurationSec}
	if stream.URL == "" || !cmsID.MatchString(res.SessionID) {
		c.closePlay(ctx, res.SessionID)
		return nil, errDPResponse
	}
	if cookie, _ := c.session(ctx); cookie != "" {
		stream.Headers = map[string]string{"Cookie": cookie}
	}
	if res.Danmaku.Supported {
		stream.Danmaku = c.endpoint(res.Danmaku.Endpoint, "/api/v1/danmaku")
	}
	for _, q := range res.Qualities {
		if q.ID == "" {
			continue
		}
		stream.Qualities = append(stream.Qualities, streamQuality{Name: firstNonempty(q.Label, q.ID), URL: q.ID})
		if q.Active {
			stream.Selected = q.ID
		}
	}
	for _, r := range res.Routes {
		if r.ID == "" {
			continue
		}
		name := firstNonempty(r.Name, r.ID)
		stream.Routes = append(stream.Routes, name)
		if r.Active {
			stream.Route = name
		}
	}
	return stream, nil
}

func (c *dpClient) closePlay(ctx context.Context, sessionID string) {
	if cmsID.MatchString(sessionID) {
		_, _ = c.read(ctx, http.MethodDelete, c.origin+"/api/v1/play/"+sessionID, nil, 4096)
	}
}

// MyDouyin segments comments in six-minute windows. Empty windows can occur
// between populated ones, including at the beginning of an episode.
func (c *dpClient) comments(ctx context.Context, endpoint string, durationSec int) (commentBatch, error) {
	raw := c.endpoint(endpoint, "/api/v1/danmaku")
	if raw == "" {
		return commentBatch{}, errDPResponse
	}
	u, _ := url.Parse(raw)
	q := u.Query()
	if q.Get("source") != dpSiteKey || q.Get("id") == "" {
		return commentBatch{}, errDPResponse
	}
	if durationSec <= 0 {
		durationSec = 60 * 60
	}
	var batch commentBatch
	for seg := 0; seg*360 < min(durationSec, 6*3600); seg++ {
		q.Set("seg", strconv.Itoa(seg))
		var res struct {
			Items []struct {
				TimeSec float64
				Text    string
			}
		}
		if err := c.call(ctx, u.Path+"?"+q.Encode(), nil, &res); err != nil {
			if len(batch.items) > 0 && ctx.Err() == nil {
				break
			}
			return commentBatch{}, err
		}
		for _, row := range res.Items {
			if row.TimeSec < float64(seg*360) || row.TimeSec >= float64((seg+1)*360) {
				continue
			}
			if txt := truncateRunes(strings.Join(strings.Fields(row.Text), " "), 60); txt != "" {
				batch.items = append(batch.items, timedComment{Second: int(row.TimeSec), Text: txt})
			}
			if len(batch.items) >= 100000 {
				return batch, nil
			}
		}
	}
	return batch, nil
}
