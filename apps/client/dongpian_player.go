package main

import (
	"context"
	"runtime"
	"slices"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The quality is an opaque, per-episode option, never a URL to play directly.
type dpChoice struct {
	route, index int
	quality      string
}

func (q dpChoice) episode(d *tvbox.VodDetail) (tvbox.Episode, bool) {
	if q.route < 0 || q.route >= len(d.Routes) || q.index < 0 || q.index >= len(d.Routes[q.route].Episodes) {
		return tvbox.Episode{}, false
	}
	return d.Routes[q.route].Episodes[q.index], true
}

// The plugin normally shares episode tokens across routes. Never carry a
// seek to another episode just because its ordinal happens to match.
func (q dpChoice) onRoute(d *tvbox.VodDetail, route int) (dpChoice, bool) {
	ep, ok := q.episode(d)
	if !ok || ep.URL == "" || route < 0 || route >= len(d.Routes) {
		return dpChoice{}, false
	}
	match := -1
	for i, other := range d.Routes[route].Episodes {
		if ep.URL == other.URL {
			if match >= 0 {
				return dpChoice{}, false
			}
			match = i
		}
	}
	return dpChoice{route: route, index: match}, match >= 0
}

type dpPlayback struct {
	choice   dpChoice
	stream   *dpStream
	video    *libraryPlayback
	chrome   androidPlayback
	failures dpFailures
}

// Match MyDouyin's nextPluginLine. A failed request and the provider
// actually opened can differ. Try neither twice at the same playhead.
type dpFailures struct {
	at   time.Duration
	seen map[string]bool
}

func (p *dpPlayback) alternate(at time.Duration) (dpChoice, bool) {
	f := &p.failures
	if f.seen == nil || (at-f.at).Abs() > 30*time.Second {
		f.seen = make(map[string]bool)
	}
	f.at = at
	list := p.stream.Qualities
	start := slices.IndexFunc(list, func(q streamQuality) bool { return q.URL == p.stream.Selected })
	f.seen[p.stream.Selected] = true
	for i := 1; i <= len(list); i++ {
		id := list[(start+i)%len(list)].URL
		if id != "" && !f.seen[id] {
			f.seen[id] = true
			q := p.choice
			q.quality = id
			return q, true
		}
	}
	return dpChoice{}, false
}

func (m *vodManager) dpPlayer(c *dpClient, d *tvbox.VodDetail, back func()) {
	t := m.task
	playing := ui.NewSignal[*dpPlayback](nil)
	route := ui.NewSignal(0)
	life, stop := context.WithCancel(t.ctx)
	release := func(stream *dpStream) {
		if stream != nil && stream.SessionID != "" {
			go func() {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				c.closePlay(ctx, stream.SessionID)
			}()
		}
	}
	ui.OnCleanup(func() {
		stop()
		if p := playing.Peek(); p != nil {
			release(p.stream)
		}
	})
	play := func(q dpChoice, automatic bool) {
		ep, ok := q.episode(d)
		if !ok || t.busy.Peek() || life.Err() != nil {
			return
		}
		old, base := playing.Peek(), t.a.api.base
		m.run(androidRecoveryLimit, func(ctx context.Context) (func(), error) {
			req, cancel := context.WithCancel(ctx)
			defer cancel()
			unlink := context.AfterFunc(life, cancel)
			defer unlink()
			v, stream, err := c.video(req, d, q.route, q.index, q.quality, base)
			if err != nil && automatic && req.Err() == nil {
				if anyLine, valid := q.onRoute(d, 0); valid && anyLine != q {
					q = anyLine
					v, stream, err = c.video(req, d, q.route, q.index, q.quality, base)
				}
			}
			if err != nil {
				return nil, err
			}
			// m.run drops results after page cancellation. Transfer ownership
			// to the visible player only when its UI callback actually runs.
			claim := context.AfterFunc(ctx, func() { release(stream) })
			return func() {
				if !claim() {
					return
				}
				if ctx.Err() != nil || life.Err() != nil || playing.Peek() != old {
					release(stream)
					return
				}
				chrome := libraryChrome(d.Vod.Title)
				chrome.quality = &episodeQuality{play: ui.NewSignal(true)}
				var failures dpFailures
				if old != nil {
					if previous, ok := old.choice.episode(d); ok && previous.URL != "" && previous.URL == ep.URL {
						chrome.quality.position = old.chrome.vodRetryPosition()
						chrome.quality.play.Set(old.chrome.quality.play.Peek())
						chrome.recovery = old.chrome.recovery
						if automatic {
							failures = old.failures
						}
					}
					if old.stream.SessionID != stream.SessionID {
						release(old.stream)
					}
				}
				t.status.Set("")
				if q.quality != "" && q.quality != stream.Selected || q.quality == "" && q.route != 0 && stream.Route != "" && d.Routes[q.route].Flag != stream.Route {
					for _, option := range stream.Qualities {
						if option.URL == stream.Selected {
							t.status.Set("所选线路暂不可用，已切换到「" + option.Name + "」")
							break
						}
					}
				}
				route.Set(q.route)
				playing.Set(&dpPlayback{choice: q, stream: stream, video: v, chrome: chrome, failures: failures})
			}, nil
		})
	}
	ui.Dynamic(func() {
		p := playing.Get()
		if p == nil {
			vodScroll(func() {
				ui.Button("返回片单").Style(touchStyle).Disabled(t.busy).OnClick(back)
				ui.Text(d.Vod.Title).Style(titleStyle)
				m.feedback()
				vodEpisodes(d, t.busy, route, func() { t.status.Set("") }, func(driveShare) {}, func(_ string, ep tvbox.Episode) {
					i := slices.Index(d.Routes[route.Peek()].Episodes, ep)
					play(dpChoice{route: route.Peek(), index: i}, false)
				})
			})
			return
		}
		active := func() bool { return life.Err() == nil && playing.Peek() == p && !t.busy.Peek() }
		m.dpWatch(d, c, p, active, func(q dpChoice, auto bool) {
			if active() {
				play(q, auto)
			}
		}, func() {
			if active() {
				t.a.setVideoFullscreen(false)
				playing.Set(nil)
				release(p.stream)
				t.status.Set("")
			}
		})
	})
}

func (m *vodManager) dpWatch(d *tvbox.VodDetail, c *dpClient, p *dpPlayback, active func() bool, play func(dpChoice, bool), back func()) {
	t, prefs := m.task, m.prefs
	q, stream, chrome := p.choice, p.stream, &p.chrome
	line := d.Routes[q.route]
	item := localEpisodeData(d.Vod, line)
	chrome.episode = line.Episodes[q.index].Name
	chrome.quick = prefs.quickSeconds()
	open, episodes := ui.NewSignal(false), ui.NewSignal(false)
	show := func(episodeTab bool) {
		episodes.Set(episodeTab)
		open.Set(true)
	}
	choose := func(index int) {
		if index != q.index {
			next := q
			next.index = index
			play(next, !prefs.DisableAutoSource)
		}
	}
	hasNext := q.index+1 < len(line.Episodes)
	if hasNext {
		chrome.nextEpisode = func() { choose(q.index + 1) }
		chrome.canAdvance = func() bool { return !t.busy.Get() }
	}
	chrome.vodSkip = &vodPlaybackSkip{retry: func() { play(q, false) }, hasNext: hasNext, seconds: prefs.OutroSeconds}
	chrome.picking = open
	chrome.openFailureSources = func() { show(false) }
	if runtime.GOOS == "android" {
		t.a.androidPlaybackBackShortcut(open)
		chrome.cinema = &cinemaActions{more: open, sources: chrome.openFailureSources, episodes: func() { show(true) }}
	}
	chrome.vodRecoveryHooks(func(_ string, eligible bool) {
		if !eligible || !active() || open.Peek() {
			return
		}
		if prefs.DisableAutoSource {
			return
		}
		if alt, ok := p.alternate(chrome.vodRetryPosition()); ok {
			play(alt, true)
			t.status.Set("播放中断，正在切换同集画质…")
		}
	})
	if chrome.recovery.rate == nil {
		chrome.recovery.rate = ui.NewSignal(prefs.speedIndex())
	}
	comments := newVODComments(chrome, prefs)
	view := ui.Current()
	var state vodRecorder
	t.a.playVODMedia(p.video, p.video.media, int64(chrome.vodRetryPosition()/time.Second), prefs, func() { show(true) }, *chrome, func(v videoState) {
		chrome.vodSkip.last = v
		if !v.Ended {
			chrome.rememberProgress(0, v)
		}
		if state.advance(v, prefs.AutoNext, hasNext) {
			view.Post(func() {
				if active() && state.ended && !chrome.quality.play.Peek() {
					chrome.nextEpisode()
				}
			})
		}
	})
	buttons := func() {
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			if q.index > 0 {
				ui.Button("上一集").Style(touchStyle).Disabled(t.busy).OnClick(func() { choose(q.index - 1) })
			}
			ui.Button("画质与线路").Style(touchStyle).OnClick(func() { show(false) })
			ui.Button("选集").Style(touchStyle).OnClick(func() { show(true) })
			if hasNext {
				ui.Button("下一集").Style(touchStyle).Disabled(t.busy).OnClick(chrome.nextEpisode)
			}
		})
	}
	ui.Show(func() bool { return !t.a.fullscreen.Get() && !t.a.pipVisible() }, func() {
		vodScroll(func() {
			ui.Text(d.Vod.Title + " · " + chrome.episode).Style(titleStyle)
			buttons()
			m.feedback()
			ui.Button("返回详情").Style(touchStyle).Disabled(t.busy).OnClick(back)
		})
	})
	body := func() {
		ui.Row().Style(rowStyle).Children(func() {
			ui.Text(chrome.episode).Style(titleStyle, equalCellStyle)
			ui.Button("关闭").Style(touchStyle).OnClick(func() { open.Set(false) })
		})
		buttons()
		m.feedback()
		ui.Show(episodes, func() {
			vodScroll(func() {
				if runtime.GOOS == "android" {
					episodeOrder(&item, q.index, choose, false)
				} else {
					desktopEpisodes(&item, q.index, choose)
				}
			})
		}, func() {
			vodScroll(func() {
				m.dpOptions(d, p, play)
				lookup := tvbox.OnlineSubQuery{Title: d.Vod.Title, Year: d.Vod.Year, IsTV: len(line.Episodes) > 1, Episode: line.Episodes[q.index].Index + 1}
				m.dpCommentTools(c, stream, comments, lookup)
				t.a.libraryTracks(*chrome, p.video.tracks)
				ui.Button("返回详情").Style(touchStyle).Disabled(t.busy).OnClick(back)
			})
		})
	}
	if runtime.GOOS == "android" {
		cinemaDrawer(open, "画质与线路 / 选集", body)
	} else {
		ui.Dialog(open, func(panel ui.Element) {
			panel.Style(s.Width(640), s.MaxWidth(s.Fill), s.Height(520), s.MaxHeight(s.Fill), s.Padding(12), s.Gap(8)).Children(body)
		})
	}
}

func (m *vodManager) dpOption(label string, current bool, selectOption func()) {
	if current {
		label += "  ✓"
	}
	ui.Button(label).Style(touchStyle).Disabled(func() bool { return current || m.task.busy.Get() }).OnClick(selectOption)
}

func (m *vodManager) dpOptions(d *tvbox.VodDetail, p *dpPlayback, play func(dpChoice, bool)) {
	q, stream := p.choice, p.stream
	ui.Text("画质").Style(titleStyle)
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, option := range stream.Qualities {
			next := q
			next.quality = option.URL
			m.dpOption(option.Name, option.URL == stream.Selected, func() { play(next, false) })
		}
	})
	ui.Text("线路").Style(titleStyle)
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for i, r := range d.Routes {
			if len(stream.Routes) > 0 && !slices.Contains(stream.Routes, r.Flag) {
				continue
			}
			if next, ok := q.onRoute(d, i); ok {
				m.dpOption(r.Flag, r.Flag == stream.Route, func() { play(next, false) })
			}
		}
	})
}
