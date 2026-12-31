package main

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo/ui"
)

// Match the same file origins as MoonDriveTarget.media. No browser session,
// subscription headers, GoTube credentials or redirects enter this client.
func driveDownloadHost(provider, raw string) string {
	if len(raw) > 16384 || strings.ContainsAny(raw, "\\#") || !cmsMediaURL(raw) {
		return ""
	}
	u, _ := url.Parse(raw)
	if u.Path == "" || u.Host != u.Hostname() {
		return ""
	}
	var domains []string
	switch provider {
	case "夸克网盘":
		domains = []string{".quark.cn", ".quarkpan.cn"}
	case "UC 网盘":
		domains = []string{".uc.cn", ".ucweb.com"}
	case "百度网盘":
		if u.Host == "pan.baidu.com" {
			return u.Host
		}
		domains = []string{".baidupcs.com"}
	case "115 网盘":
		domains = []string{".115cdn.com", ".115.com"}
	case "阿里云盘":
		domains = []string{".alipan.com", ".aliyundrive.com", ".aliyundrive.net", ".alipan.net"}
	}
	for _, suffix := range domains {
		if strings.HasSuffix(u.Host, suffix) && len(u.Host) > len(suffix) {
			return u.Host
		}
	}
	return ""
}
func driveFileResponse(resp *http.Response) bool {
	mime, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	mime = strings.ToLower(strings.TrimSpace(mime))
	encoding := resp.Header.Get("Content-Encoding")
	return (encoding == "" || encoding == "identity") && (strings.HasPrefix(mime, "video/") || mime == "application/octet-stream")
}

func checkDriveDownload(ctx context.Context, hc *http.Client, raw string) bool {
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Range", "bytes=0-0")
	req.Header.Set("Accept-Encoding", "identity")
	resp, err := hc.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	total, ok := strings.CutPrefix(resp.Header.Get("Content-Range"), "bytes 0-0/")
	size, err := strconv.ParseInt(total, 10, 64)
	if !ok || err != nil || size <= 0 || size > 1<<42 || resp.StatusCode != 206 || !driveFileResponse(resp) {
		return false
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2))
	return err == nil && len(data) == 1
}

// Serve a single file under a random loopback path for this player only.
func serveDriveDownload(ctx context.Context, provider, raw string) (string, error) {
	if driveDownloadHost(provider, raw) == "" {
		return "", errCMS
	}
	hc := newCMSHTTP()
	hc.Timeout = 0
	hc.Transport.(*http.Transport).ResponseHeaderTimeout = 12 * time.Second
	base, err := media.ServeLocal(ctx, hc, "drive", func(w http.ResponseWriter, r *http.Request, leaf string) {
		if leaf != "video" {
			http.NotFound(w, r)
			return
		}
		req, err := http.NewRequestWithContext(r.Context(), r.Method, raw, nil)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		if value := r.Header.Get("Range"); value != "" {
			req.Header.Set("Range", value)
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, err := hc.Do(req)
		if err != nil {
			w.WriteHeader(502)
			return
		}
		defer resp.Body.Close()
		if (resp.StatusCode != 200 && resp.StatusCode != 206) || !driveFileResponse(resp) {
			w.WriteHeader(502)
			return
		}
		for _, key := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges"} {
			if v := resp.Header.Get(key); v != "" {
				w.Header().Set(key, v)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(resp.StatusCode)
		if r.Method == "GET" {
			_, _ = io.Copy(w, resp.Body)
		}
	})
	if err != nil {
		hc.CloseIdleConnections()
		return "", err
	}
	return base + "video", nil
}

func (a *app) driveDownloadPlayer(provider, raw string) {
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	source, err := serveDriveDownload(life, provider, raw)
	if err != nil {
		ui.Text("无法打开网盘视频").Style(dangerStyle)
		return
	}
	prefs := a.store.loadSettings()
	prefs.IntroSeconds, prefs.OutroSeconds = 0, 0
	chrome := libraryChrome(provider + "视频")
	a.playResolvedMedia(source, 0, prefs, false, nil, chrome, func(videoState) {})
	a.driveTrackControls(chrome)
}
