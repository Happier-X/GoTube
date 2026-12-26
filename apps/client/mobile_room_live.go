package main

import (
	"context"
	"errors"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

func (a *app) roomLivePicker(publish func(roomVideo)) {
	cfg := a.mobileConfig.Peek()
	if !cfg.CanWatchLive {
		return
	}
	open := ui.NewSignal(false)
	ui.Button("选择同步直播").Style(touchStyle).OnClick(func() { open.Set(true) })
	mobile.Sheet(open, mobile.SheetOptions{Label: "选择直播", Detents: []float32{.72, .95}}, func() {
		source := ui.NewSignal("")
		query := ui.NewSignal("")
		reload := ui.NewSignal(0)
		refresh := func() { reload.Set(reload.Peek() + 1) }
		choose := func(v roomVideo) { open.Set(false); publish(v) }
		ui.Column().Style(s.Width(s.Fill), s.Padding(14), s.Gap(8), s.Height(s.Fill)).Children(func() {
			ui.Row().Style(rowStyle).Children(func() {
				ui.Show(func() bool { return source.Get() != "" }, func() { ui.Button("返回").OnClick(func() { source.Set(""); query.Set("") }) })
				ui.TextInput(query).Placeholder("搜索订阅频道").Style(equalCellStyle, s.MinHeight(44))
			})
			ui.ScrollView().Style(scrollBodyStyle).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
					ui.Dynamic(func() {
						reload.Get()
						key := source.Get()
						ui.Text("电视直播").Style(titleStyle)
						listPage(a, func(ctx context.Context, c *apiClient) ([]liveItem, error) { return c.liveItems(ctx, key) }, refresh, func(items []liveItem) {
							ui.Dynamic(func() {
								for _, v := range items {
									if key == "" {
										ui.Button(v.Name).Style(touchStyle, s.Width(s.Fill)).OnClick(func() { source.Set(v.Key) })
									} else if v.ID != "" && strings.Contains(strings.ToLower(v.Name+" "+v.Group), strings.ToLower(strings.TrimSpace(query.Get()))) {
										ui.Button(v.Name).Style(touchStyle, s.Width(s.Fill)).Disabled(!isAllowedPlaybackURL(v.URL)).OnClick(func() {
											// Web clients select television channels by ID. Never broadcast a signed URL.
											choose(roomVideo{Type: "live", ChannelID: v.ID, ChannelName: v.Name})
										})
									}
								}
							})
						})
					})
				})
			})
		})
	})
}

// Resolve only channels returned by this user's catalog. The peer's URL
// distinguishes web rooms from TV but is never used as a media address.
func (c *apiClient) resolveRoomLive(ctx context.Context, cfg androidHomeConfig, v roomVideo) (liveItem, error) {
	denied := errors.New("当前账号无权访问或找不到此频道")
	if v.ChannelID == "" {
		return liveItem{}, denied
	}
	if _, tail, ok := strings.Cut(v.ChannelURL, ":"); ok && !strings.HasPrefix(tail, "//") {
		return liveItem{}, denied
	}
	sep := strings.LastIndexByte(v.ChannelID, '-')
	if !cfg.CanWatchLive || sep <= 0 {
		return liveItem{}, denied
	}
	sources, err := c.liveItems(ctx, "")
	if err != nil {
		return liveItem{}, err
	}
	for _, source := range sources {
		if source.Key != v.ChannelID[:sep] {
			continue
		}
		channels, err := c.liveItems(ctx, source.Key)
		if err != nil {
			return liveItem{}, err
		}
		for _, ch := range channels {
			if ch.ID == v.ChannelID && isAllowedPlaybackURL(ch.URL) {
				return ch, nil
			}
		}
		break
	}
	return liveItem{}, denied
}

func (a *app) roomLive(v roomVideo, owner bool) {
	retry := ui.NewSignal(0)
	ui.Dynamic(func() {
		retry.Get()
		cfg := a.mobileConfig.Peek()
		listPage(a, func(ctx context.Context, c *apiClient) ([]liveItem, error) {
			item, err := c.resolveRoomLive(ctx, cfg, v)
			return []liveItem{item}, err
		}, func() { retry.Set(retry.Peek() + 1) }, func(items []liveItem) {
			a.playVideoWithSettings(items[0].URL, 0, settings{}, true, nil, androidPlayback{title: items[0].Name, readOnly: !owner}, func(videoState) {})
		})
	})
}
