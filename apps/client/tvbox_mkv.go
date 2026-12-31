package main

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func mkvCandidate(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".mkv") && cmsMediaURL(raw)
}

// Keep the original episode identity for history, source recovery and DLNA.
// Only the local player receives the temporary remux URL.
func (a *app) mkvPlayer(raw string, position int64, prefs settings, picker func(), chrome androidPlayback, save func(videoState)) {
	a.mkvPlayerWithClient(raw, position, prefs, picker, chrome, save, newCMSHTTP)
}

func (a *app) mkvPlayerWithClient(raw string, position int64, prefs settings, picker func(), chrome androidPlayback, save func(videoState), newClient func() *http.Client) {
	audio, sub := ui.NewSignal(uint64(0)), ui.NewSignal(uint64(0))
	direct := ui.NewSignal(false)
	resume := position
	capture := func(v videoState) {
		if v.Ready && v.DurationMS > 0 && !v.Ended {
			resume = v.PositionMS / 1000
		}
		save(v)
	}
	ui.Dynamic(func() {
		if direct.Get() {
			a.playResolvedMedia(raw, resume, prefs, false, picker, chrome, capture)
			return
		}
		number := audio.Get()
		stream := ui.NewSignal[*media.Stream](nil)
		life, stop := context.WithCancel(context.Background())
		ui.OnCleanup(stop)
		go func() {
			client := newClient()
			client.Timeout = 30 * time.Second
			route, err := media.Open(life, client, raw, number)
			if err != nil {
				client.CloseIdleConnections()
			}
			a.win.Update(func() {
				if life.Err() != nil {
					return
				}
				if err != nil {
					direct.Set(true)
					return
				}
				stream.Set(route)
			})
		}()
		ui.Dynamic(func() {
			route := stream.Get()
			if route == nil {
				ui.Text("正在读取 MKV 音轨和字幕").Style(mutedStyle)
				ui.Button("直接播放原文件").Style(touchStyle).OnClick(func() { direct.Set(true) })
				return
			}
			current := chrome
			if current.subtitles == nil {
				current.subtitles = ui.NewSignalFunc([]subtitleCue(nil), nil)
			}
			current.embeddedCaption = func(ms int64) string {
				track := sub.Get()
				if track == 0 || len(current.subtitles.Get()) != 0 {
					return ""
				}
				return truncateRunes(route.Caption(track, time.Duration(ms)*time.Millisecond), 500)
			}
			a.playResolvedMedia(route.URL, resume, prefs, false, picker, current, capture)
			ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					for _, track := range route.Audio {
						ui.Button("音轨 · " + track.Label).Style(touchStyle).Disabled(func() bool { return track.TrackNum == route.Active }).OnClick(func() { audio.Set(track.TrackNum) })
					}
					for _, track := range route.Subtitles {
						if strings.Contains(track.Codec, "PGS") {
							continue
						}
						ui.Button("字幕 · " + track.Label).Style(touchStyle).Disabled(func() bool { return track.TrackNum == sub.Get() && len(current.subtitles.Get()) == 0 }).OnClick(func() {
							current.subtitles.Set(nil)
							if current.subtitleDelay != nil {
								current.subtitleDelay.Set(0)
							}
							sub.Set(track.TrackNum)
						})
					}
					ui.Show(func() bool { return sub.Get() != 0 && len(current.subtitles.Get()) == 0 }, func() {
						if current.subtitleDelay != nil {
							subtitleTiming(current.subtitleDelay)
						}
						ui.Button("关闭内嵌字幕").Style(touchStyle).OnClick(func() {
							sub.Set(0)
							if current.subtitleDelay != nil {
								current.subtitleDelay.Set(0)
							}
						})
					})
					ui.Button("播放原文件").Style(touchStyle).OnClick(func() { direct.Set(true) })
				})
			})
		})
	})
}
