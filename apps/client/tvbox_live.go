package main

import (
	"context"
	"fmt"
	"net/http"
	"runtime"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const livePlaylist tvbox.RemoteKind = "live-playlist"

type liveLine struct {
	title, raw     string
	headers        map[string]string
	remaining      []liveLine
	proxy, retried bool
}

// Rotate only within the selected channel. Never retry aliases of the same URL.
func liveRotation(ch tvbox.LiveChannel, start int) *liveLine {
	var first *liveLine
	seen := map[string]bool{}
	for off := range ch.URLs {
		i := (start + off) % len(ch.URLs)
		raw := ch.URLs[i]
		if seen[raw] || !cmsMediaURL(raw) {
			continue
		}
		seen[raw] = true
		name := ch.Name
		if len(ch.URLs) > 1 {
			name = fmt.Sprintf("%s · 线路 %d", name, i+1)
		}
		line := liveLine{title: name, raw: raw, headers: ch.Headers}
		if first == nil {
			first = &line
		} else {
			first.remaining = append(first.remaining, line)
		}
	}
	return first
}

func (line liveLine) next() *liveLine {
	if len(line.remaining) == 0 {
		return nil
	}
	next := line.remaining[0]
	next.remaining = line.remaining[1:]
	next.proxy = line.proxy
	return &next
}

// A subscription may name depots on other hosts. Scope each configuration
// GET separately. External playlists still use a single fixed origin.
type liveConfigRequest struct{ base http.RoundTripper }

func (l liveConfigRequest) RoundTrip(r *http.Request) (*http.Response, error) {
	lib, err := publicLibrary(r.URL.String(), livePlaylist)
	if err != nil || r.Host != lib.Name {
		return nil, errCMS
	}
	return libraryRequest{lib.Name, l.base, true}.RoundTrip(r)
}

func (p *libraryPage) fetchLive(ctx context.Context, base *http.Client) error {
	src := p.selected
	scoped := *base
	scoped.Transport = liveConfigRequest{base.Transport}
	client := tvbox.NewLibraryReader(&scoped)
	if src == nil {
		sub := p.subscription
		sub.URL = p.lib.BaseURL
		cfg, err := client.LoadLiveSubscription(ctx, sub, p.depotURL, tvbox.LivePolicy{
			AllowList: func(raw string) bool {
				_, err := publicLibrary(raw, livePlaylist)
				return err == nil
			},
			AllowChannel: cmsMediaURL,
		})
		if err != nil {
			return err
		}
		p.switched = p.depotURL != "" && !cfg.InDepot(p.depotURL) ||
			p.depotURL == "" && len(cfg.Depots) > 0 && !cfg.InDepot(cfg.Depots[0].URL)
		p.depots, p.depotURL = cfg.Depots, cfg.ActiveDepot
		p.sources, p.groups = cfg.Lives, nil
		// An embedded playlist needs no second request or selection screen.
		if len(p.sources) > 1 || p.sources[0].URL != "" {
			return nil
		}
		src = &p.sources[0]
		p.sources = nil
	}
	if src.URL != "" {
		lib, err := publicLibrary(src.URL, livePlaylist)
		if err != nil {
			return err
		}
		// Scope this GET to the host displayed on the selected source button.
		scoped.Transport = libraryRequest{lib.Name, base.Transport, true}
	}
	selected := *src
	selected.Remote = true
	selected.Headers = mergeHeaderMaps(nil, src.Headers)
	groups, err := client.LoadLive(ctx, selected)
	if err != nil {
		return err
	}
	p.groups, err = publicLiveGroups(groups)
	return err
}

func depotLabel(d tvbox.Depot) string {
	lib, _ := publicLibrary(d.Address(), livePlaylist)
	if d.Name == "" {
		return lib.Name
	}
	return d.Name + " · " + lib.Name
}

func liveDepots(p *libraryPage, busy *ui.Signal[bool], choose func(libraryPage)) {
	depotPicker(p.depots, p.depotURL, p.switched, busy, func(url string) { choose(p.reloadLive(url)) })
}

func depotPicker(depots []tvbox.Depot, active string, switched bool, busy *ui.Signal[bool], choose func(string)) {
	if len(depots) == 0 {
		return
	}
	for _, d := range depots {
		if d.URL == active {
			prefix := "当前仓库 · "
			if switched {
				prefix = "已自动切换至 "
			}
			ui.Text(prefix + depotLabel(d)).Style(mutedStyle)
			break
		}
	}
	if len(depots) < 2 {
		return
	}
	open := ui.NewSignal(false)
	ui.Button(func() string {
		if open.Get() {
			return "收起仓库"
		}
		return "切换仓库"
	}).Style(touchStyle).Disabled(busy).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		limit := ui.NewSignal(50)
		ui.Dynamic(func() {
			count := min(limit.Get(), len(depots))
			for i, d := range depots[:count] {
				label := fmt.Sprintf("%d · %s", i+1, depotLabel(d))
				ui.Button(label).Style(touchStyle).Disabled(func() bool { return busy.Get() || d.URL == active }).OnClick(func() {
					choose(d.URL)
				})
			}
			if count < len(depots) {
				ui.Button("显示更多仓库").Style(touchStyle).OnClick(func() { limit.Set(limit.Peek() + 50) })
			}
		})
	})
}

func liveSources(sources []tvbox.LiveSource, busy *ui.Signal[bool], limit *ui.Signal[int], choose func(tvbox.LiveSource)) {
	ui.Text("选择直播源").Style(titleStyle)
	ui.Dynamic(func() {
		count := min(limit.Get(), len(sources))
		for _, src := range sources[:count] {
			label := src.Name
			if src.URL != "" {
				lib, err := publicLibrary(src.URL, livePlaylist)
				if err != nil {
					continue
				}
				label += " · " + lib.Name
			}
			ui.Button(label).Style(touchStyle).Disabled(busy).OnClick(func() { choose(src) })
		}
		if count < len(sources) {
			ui.Button("显示更多").Style(touchStyle).OnClick(func() { limit.Set(limit.Peek() + 50) })
		}
	})
}

func publicLiveGroups(groups []tvbox.LiveGroup) ([]tvbox.LiveGroup, error) {
	filtered := groups[:0]
	for _, group := range groups {
		channels := group.Channels[:0]
		for _, ch := range group.Channels {
			urls := ch.URLs[:0]
			for _, raw := range ch.URLs {
				if cmsMediaURL(raw) {
					urls = append(urls, raw)
				}
			}
			if len(urls) == 0 {
				continue
			}
			ch.URLs = urls
			ch.Headers = mergeHeaderMaps(nil, ch.Headers)
			channels = append(channels, ch)
		}
		if len(channels) > 0 {
			group.Channels = channels
			filtered = append(filtered, group)
		}
	}
	if len(filtered) == 0 {
		return nil, errCMS
	}
	return filtered, nil
}

func (line liveLine) play(ctx context.Context) (*libraryPlayback, error) {
	for current := &line; current != nil; current = current.next() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if video, err := current.open(ctx); err == nil {
			video.nextLine = current.next()
			if !current.retried {
				retry := *current
				retry.retried = true
				video.retryLine = &retry
			}
			return video, nil
		}
	}
	return nil, errCMS
}

func (line liveLine) open(ctx context.Context) (*libraryPlayback, error) {
	if !cmsMediaURL(line.raw) {
		return nil, errCMS
	}
	media := line.raw
	if runtime.GOOS == "android" && !line.proxy && len(line.headers) > 0 && !dashManifest(media) {
		// Keep VOD ad filtering and account state out of the live relay.
		var err error
		media, err = (&apiClient{}).preparePlayableMedia(ctx, media, line.headers)
		if err != nil {
			return nil, err
		}
	}
	return &libraryPlayback{title: line.title, media: media, headers: mergeHeaderMaps(nil, line.headers), live: true}, nil
}

func liveDirectory(groups []tvbox.LiveGroup, keyword *ui.Signal[string], busy *ui.Signal[bool], limit *ui.Signal[int], play func(liveLine)) {
	ui.TextInput(keyword).Placeholder("搜索分组或频道").Style(s.Width(s.Fill))
	ui.Dynamic(func() {
		q := strings.ToLower(strings.TrimSpace(keyword.Get()))
		count := 0
		maxRows := limit.Get()
		for _, group := range groups {
			shown := false
			matchGroup := strings.Contains(strings.ToLower(group.Name), q)
			for _, ch := range group.Channels {
				if !matchGroup && !strings.Contains(strings.ToLower(ch.Name), q) {
					continue
				}
				for i := range ch.URLs {
					if count >= maxRows {
						ui.Button("显示更多").Style(touchStyle).OnClick(func() { limit.Set(limit.Peek() + 50) })
						return
					}
					if !shown {
						ui.Text(group.Name).Style(titleStyle)
						shown = true
					}
					name := ch.Name
					if len(ch.URLs) > 1 {
						name = fmt.Sprintf("%s · 线路 %d", name, i+1)
					}
					ui.Button(name).Style(touchStyle).Disabled(busy).OnClick(func() {
						if first := liveRotation(ch, i); first != nil {
							play(*first)
						}
					})
					count++
				}
			}
		}
		if count == 0 {
			ui.Text("没有匹配的频道").Style(mutedStyle)
		}
	})
}
