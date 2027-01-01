// Adapted from MyDouyin ce63a428cf4f internal/tvbox/client.go. See internal/mytv/NOTICE.
package main

import (
	"context"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/netproxy"
	"github.com/egoist/mygo/ui"
)

func vodProxyURL(raw string) *url.URL {
	u, err := netproxy.Parse(raw)
	if err != nil || u == nil || u.Hostname() == "" || u.User != nil || u.Path != "" && u.Path != "/" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.HasSuffix(u.Host, ":") || u.Port() != "" && (atoi(u.Port()) <= 0 || atoi(u.Port()) > 65535) {
		return nil
	}
	u.Path = ""
	return u
}
func vodProxyPreferences(p settings, save func(func(*settings)) bool) {
	open := ui.NewSignal(false)
	ui.Button("影视代理").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		raw, status := ui.NewSignal(p.VODProxy), ui.NewSignal("")
		ui.Text("用于本机点播目录、搜索和内置播放。点播视频优先直连，失败后尝试代理，成功后记住该域名 30 分钟。直播可单独启用，优先代理，失败后直连。请使用可信代理。留空关闭，重新打开页面生效。").Style(mutedStyle)
		live := ui.NewSignal(p.LiveProxyEnabled)
		ui.Dynamic(func() {
			label := "直播使用代理：关"
			if live.Get() {
				label = "直播使用代理：开"
			}
			ui.Button(label).Style(touchStyle).OnClick(func() {
				next := !live.Peek()
				if save(func(st *settings) { st.LiveProxyEnabled = next }) {
					p.LiveProxyEnabled = next
					live.Set(next)
				}
			})
		})
		ui.TextInput(raw).Label("HTTP(S) 或 SOCKS5(H) 代理地址")
		ui.Button("保存影视代理").Style(touchStyle).OnClick(func() {
			value := strings.TrimSpace(raw.Peek())
			if value != "" {
				u := vodProxyURL(value)
				if u == nil {
					status.Set("请输入无账号、密码和路径的代理地址，例如 http://127.0.0.1:7890")
					return
				}
				value = u.String()
			}
			if save(func(st *settings) { st.VODProxy = value }) {
				p.VODProxy = value
				raw.Set(value)
				status.Set("影视代理已更新")
			}
		})
		ui.Text(status).Style(mutedStyle)
	})
}

// A trusted proxy resolves the destination itself. Also check local DNS before
// sending a CONNECT request. Direct traffic retains its public-only dialer.
func proxyDestination(ctx context.Context, u *url.URL) bool {
	if !cmsMediaURL(u.String()) || u.Port() != "" && u.Port() != "443" {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", u.Hostname())
	if err != nil || len(ips) == 0 {
		return false
	}
	for _, ip := range ips {
		if !publicMediaAddress(netip.AddrPortFrom(ip, 443)) {
			return false
		}
	}
	return true
}
func (p settings) liveProxy() string {
	if p.LiveProxyEnabled && vodProxyURL(p.VODProxy) != nil {
		return p.VODProxy
	}
	return ""
}

func vodHTTP(raw string, media bool) *http.Client {
	return playbackHTTP(raw, media, false)
}

func playbackHTTP(raw string, media, live bool) *http.Client {
	c := newCMSHTTP()
	direct := c.Transport.(*http.Transport)
	if media {
		// Resolve relative playlists from the final URL. Never transfer the
		// source's headers to another origin through a redirect.
		c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) > 5 || !cmsMediaURL(req.URL.String()) || !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				return http.ErrUseLastResponse
			}
			return nil
		}
		c.Timeout = 0
		direct.ResponseHeaderTimeout = 10 * time.Second
		direct.TLSHandshakeTimeout = 8 * time.Second
	}
	u := vodProxyURL(raw)
	if u == nil {
		return c
	}
	via := direct.Clone()
	via.DialContext = (&net.Dialer{Timeout: 4 * time.Second}).DialContext
	via.Proxy = func(r *http.Request) (*url.URL, error) {
		if !proxyDestination(r.Context(), r.URL) {
			return nil, errCMS
		}
		return u, nil
	}
	c.Transport = via
	if media {
		// Live starts at the proxy every time, independent of VOD host history.
		c.Transport = &vodMediaTransport{direct: direct, via: via, proxy: u.String(), memo: &vodProxyMemo, proxyFirst: live}
	}
	return c
}

type vodHostMemo struct {
	sync.Mutex
	until map[string]time.Time
}

var vodProxyMemo vodHostMemo

func (m *vodHostMemo) known(key string, now time.Time) bool {
	m.Lock()
	defer m.Unlock()
	return now.Before(m.until[key])
}
func (m *vodHostMemo) mark(key string, now time.Time, ok bool) {
	m.Lock()
	defer m.Unlock()
	if !ok {
		delete(m.until, key)
		return
	}
	if m.until == nil || len(m.until) >= 512 {
		m.until = make(map[string]time.Time)
	}
	m.until[key] = now.Add(30 * time.Minute)
}

type vodMediaTransport struct {
	proxyFirst  bool
	direct, via http.RoundTripper
	proxy       string
	memo        *vodHostMemo
}

func (tr *vodMediaTransport) CloseIdleConnections() {
	for _, rt := range []http.RoundTripper{tr.direct, tr.via} {
		if c, ok := rt.(interface{ CloseIdleConnections() }); ok {
			c.CloseIdleConnections()
		}
	}
}
func (tr *vodMediaTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" && r.Method != "HEAD" || r.Body != nil || !cmsMediaURL(r.URL.String()) || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
		return tr.direct.RoundTrip(r)
	}
	key := tr.proxy + "\n" + strings.ToLower(r.URL.Hostname())
	known := !tr.proxyFirst && tr.memo.known(key, time.Now())
	first, second := tr.direct, tr.via
	if tr.proxyFirst || known {
		first, second = second, first
	}
	resp, err := first.RoundTrip(r.Clone(r.Context()))
	if err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 || r.Context().Err() != nil {
		return resp, err
	}
	if resp != nil {
		resp.Body.Close()
	}
	if known {
		tr.memo.mark(key, time.Now(), false)
	}
	resp, err = second.RoundTrip(r.Clone(r.Context()))
	if !tr.proxyFirst && !known && err == nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		tr.memo.mark(key, time.Now(), true)
	}
	return resp, err
}
