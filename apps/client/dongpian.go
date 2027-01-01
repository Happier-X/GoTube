package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func (a *app) dpPage() {
	m := a.newVODManager(false)
	if m == nil {
		a.backButton()
		return
	}
	ui.OnCleanup(func() {
		if a.exitFullscreen != nil {
			a.exitFullscreen()
		}
	})
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		ui.Show(func() bool { return m.state.Get() != nil }, func() {
			m.dpCatalog(a.router.Back)
		}, m.task.feedback)
	})
}

func (m *vodManager) dpCommentTools(c *dpClient, stream *dpStream, comments *vodComments, lookup tvbox.OnlineSubQuery) {
	m.commentToolsWithFeed(comments, lookup, stream.Danmaku, func(ctx context.Context) (commentBatch, error) {
		return c.comments(ctx, stream.Danmaku, stream.DurationSec)
	})
}

// Keep the Web login out of URLs, general playback headers and the player.
// The relay fetches manifests, segments and byte ranges through this scope.
type dpMediaScope struct {
	base         http.RoundTripper
	host, cookie string
}

func (s dpMediaScope) allows(u *url.URL) bool {
	return u != nil && u.Scheme == "https" && u.User == nil && u.Host == s.host &&
		strings.HasPrefix(u.Path, "/media/") && libraryPath(u.Path) && u.Fragment == ""
}

func (s dpMediaScope) RoundTrip(req *http.Request) (*http.Response, error) {
	if !s.allows(req.URL) || req.Host != s.host || req.Response != nil ||
		(req.Method != http.MethodGet && req.Method != http.MethodHead) {
		return nil, errCMS
	}
	r := req.Clone(req.Context())
	r.Header.Del("Authorization")
	r.Header.Del("Cookie")
	if s.cookie != "" {
		r.Header.Set("Cookie", s.cookie)
	}
	return s.base.RoundTrip(r)
}

func (s dpMediaScope) CloseIdleConnections() {
	if tr, ok := s.base.(interface{ CloseIdleConnections() }); ok {
		tr.CloseIdleConnections()
	}
}

func (c *dpClient) video(ctx context.Context, d *tvbox.VodDetail, route, index int, quality, base string) (*libraryPlayback, *dpStream, error) {
	if d == nil || route < 0 || route >= len(d.Routes) || index < 0 || index >= len(d.Routes[route].Episodes) {
		return nil, nil, errors.New("请选择有效的线路和集数")
	}
	line := d.Routes[route]
	ep := line.Episodes[index]
	stream, err := c.play(ctx, d.Vod.ID, line.Flag, ep, ep.Index, quality)
	if err != nil {
		return nil, nil, err
	}
	origin, _ := url.Parse(c.origin)
	scope := &dpMediaScope{host: origin.Host, cookie: stream.Headers["Cookie"]}
	u, err := url.Parse(stream.URL)
	if err != nil || !scope.allows(u) || !cmsMediaURL(stream.URL) || platformMediaURLProblem(stream.URL, base) != "" || ctx.Err() != nil {
		closeCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		c.closePlay(closeCtx, stream.SessionID)
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, errors.New("懂片帝返回的播放地址不可用，请切换线路")
	}
	return &libraryPlayback{title: strings.TrimSpace(d.Vod.Title + " " + ep.Name), media: stream.URL, dpScope: scope}, stream, nil
}
