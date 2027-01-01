package main

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"runtime"
	"slices"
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

// Match Chinese language tags without treating e.g. "Chichewa" as Chinese.
var mkvChinese = regexp.MustCompile(`(?i)(?:^|[^a-z])(zh|zho|chi|chs|cht|chinese|cmn|mandarin)(?:$|[^a-z])|中文|汉语|漢語|国语|國語|简体|簡體|繁體|繁体|中英|双语|雙語`)

// MyDouyin 224818d0, internal/app/{subtitle_picture,tv_player}.go.
// Prefer a text track when available. Only auto-enable a picture in the
// requested language, since a default PGS may be in a different language.
func pickMKVSubtitle(tracks []media.SubtitleTrack) uint64 {
	var pick uint64
	best := 0
	text := slices.ContainsFunc(tracks, func(t media.SubtitleTrack) bool { return !t.Picture() })
	for _, t := range tracks {
		if t.TrackNum == 0 || text && t.Picture() {
			continue
		}
		score := 0
		switch {
		case mkvChinese.MatchString(t.Language + " " + t.Name + " " + t.Label):
			score = 3
			if t.Default || t.Forced {
				score++
			}
		case t.Picture():
			continue
		case t.Forced:
			score = 2
		case t.Default:
			score = 1
		}
		if score > best {
			best, pick = score, t.TrackNum
		}
	}
	return pick
}

func mkvResume(position int64, v videoState) int64 {
	if v.Ready && v.DurationMS > 0 && !v.Ended {
		return v.PositionMS / 1000
	}
	return position
}

func (a *app) mkvPlayerWithClient(raw string, position int64, prefs settings, picker func(), chrome androidPlayback, save func(videoState), newClient func() *http.Client) {
	audio, manual := ui.NewSignal(uint64(0)), ui.NewSignal(uint64(0))
	direct := ui.NewSignal(false)
	var fallback desktopAudioFallback
	var dolbyUnavailable bool
	audioNotice := ui.NewSignal("")
	resume := position
	capture := func(v videoState) {
		resume = mkvResume(resume, v)
		save(v)
	}
	ui.Dynamic(func() {
		if direct.Get() {
			// Keep the caller's verified URL, including any header/proxy relay.
			// Library playback has no vodSkip to select the Media3 view.
			original := chrome
			original.dolbyUnavailable = dolbyUnavailable
			if runtime.GOOS == "android" {
				original.boxMedia = true
			}
			a.playResolvedMedia(raw, resume, prefs, false, picker, original, capture)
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
					dolbyUnavailable = errors.Is(err, media.ErrDolbyUnavailable)
					direct.Set(true)
					return
				}
				if number == 0 {
					i := preferredTrack(chrome.recorder.audioChoice(), route.Audio, func(t media.AudioTrack) string { return t.Label })
					if i >= 0 && route.Audio[i].TrackNum != route.Active {
						audio.Set(route.Audio[i].TrackNum)
						return
					}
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
			if runtime.GOOS == "windows" {
				current.hevcVideo = route.HEVC
				current.tryOtherAudio = func(code string) bool {
					if life.Err() != nil || audio.Peek() != number {
						return false
					}
					next := fallback.next(route.Audio, route.Active, code)
					if next == 0 {
						return false
					}
					audioNotice.Set("原音轨解码失败，已切换音轨。")
					audio.Set(next)
					return true
				}
			}
			if current.subtitles == nil {
				current.subtitles = ui.NewSignalFunc([]subtitleCue(nil), nil)
			}
			auto := pickMKVSubtitle(route.Subtitles)
			key := current.recorder.subtitleChoice()
			if key == "off" {
				auto = 0
			} else if sub, ok := strings.CutPrefix(key, "embed:"); ok {
				if i := preferredTrack(sub, route.Subtitles, func(t media.SubtitleTrack) string { return t.Label }); i >= 0 {
					auto = route.Subtitles[i].TrackNum
				}
			}
			ui.Watch(func() bool { return len(current.subtitles.Get()) > 0 }, func(active, _ bool) {
				if active {
					manual.Set(0)
				}
			})
			// The nil signal value means no external, AI or explicit off choice.
			// Keep a manual track across audio-only remounts.
			selected := func() uint64 {
				cues := current.subtitles.Get()
				if len(cues) > 0 {
					return 0
				}
				if cues == nil {
					return auto
				}
				return manual.Get()
			}
			var frame subtitleFrame
			refresh := ui.NewSignal(0)
			var pending *time.Timer
			ui.OnCleanup(func() {
				frame.show(nil)
				if pending != nil {
					pending.Stop()
				}
			})
			current.embeddedCaption = func(ms int64) string {
				track := selected()
				if track == 0 {
					return frame.show(nil)
				}
				if slices.ContainsFunc(route.Subtitles, func(t media.SubtitleTrack) bool { return t.TrackNum == track && t.Picture() }) {
					refresh.Get()
					pic, next, reading := route.SubtitlePicture(track, time.Duration(ms)*time.Millisecond)
					if reading && pending == nil {
						pending = time.AfterFunc(next, func() {
							a.win.Update(func() {
								if life.Err() == nil {
									pending = nil
									refresh.Set(refresh.Peek() + 1)
								}
							})
						})
					}
					return frame.show(pic)
				}
				frame.show(nil)
				return truncateRunes(route.Caption(track, time.Duration(ms)*time.Millisecond), 500)
			}
			a.playResolvedMedia(route.URL, resume, prefs, false, picker, current, capture)
			ui.Show(func() bool { return audioNotice.Get() != "" && !a.fullscreen.Get() }, func() { ui.Text(audioNotice).Style(mutedStyle) })
			ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					original := func() {
						ui.Button("播放原文件").Style(touchStyle).OnClick(func() { direct.Set(true) })
					}
					if runtime.GOOS == "android" {
						original()
					}
					for _, track := range route.Audio {
						ui.Button("音轨 · " + track.Label).Style(touchStyle).Disabled(func() bool { return track.TrackNum == route.Active }).OnClick(func() {
							chrome.recorder.rememberAudio(track.Label)
							audioNotice.Set("")
							fallback = desktopAudioFallback{}
							audio.Set(track.TrackNum)
						})
					}
					for _, track := range route.Subtitles {
						ui.Button("字幕 · " + track.Label).Style(touchStyle).Disabled(func() bool { return track.TrackNum == selected() }).OnClick(func() {
							current.render.setSubtitle("")
							current.subtitles.Set([]subtitleCue{})
							if current.subtitleDelay != nil {
								current.subtitleDelay.Set(0)
							}
							manual.Set(track.TrackNum)
							current.recorder.rememberSubtitle("embed:" + trackKey(track.Label))
						})
					}
					ui.Show(func() bool { return selected() != 0 }, func() {
						if current.subtitleDelay != nil {
							subtitleTiming(current.subtitleDelay)
						}
						ui.Button("关闭内嵌字幕").Style(touchStyle).OnClick(func() {
							current.recorder.rememberSubtitle("off")
							manual.Set(0)
							current.subtitles.Set([]subtitleCue{})
							if current.subtitleDelay != nil {
								current.subtitleDelay.Set(0)
							}
						})
					})
					if runtime.GOOS != "android" {
						original()
					}
				})
			})
		})
	})
}
