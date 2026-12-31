package main

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) androidPlaybackWhileVisible(path string, content func()) {
	// MyGo keeps pages on either side of the current history entry mounted.
	// Only the visible playback route should own the player and recovery work.
	ui.Show(func() bool { return a.router.Path() == path }, func() {
		ui.OnCleanup(func() {
			if !strings.HasPrefix(a.router.Path(), "/play/") && a.exitFullscreen != nil {
				a.exitFullscreen()
			}
		})
		content()
	})
}

func (a *app) androidPlaybackBack(picking *ui.Signal[bool]) {
	if picking != nil && picking.Peek() {
		picking.Set(false)
		return
	}
	a.androidBack()
}

func (a *app) androidPlaybackBackShortcut(picking *ui.Signal[bool]) {
	// MyGo offers Escape first for Android Back. Its dialogs dismiss before
	// this shortcut runs, and the shortcut lives only as long as this route.
	ui.Shortcut(0, ui.KeyEscape, func() { a.androidPlaybackBack(picking) })
}

func (a *app) androidPlaybackLoadingHeader(picking *ui.Signal[bool]) {
	ui.Row().Style(rowStyle, s.Padding(0, 8), s.Background(s.Palette.Surface)).Children(func() {
		playbackIconButton("返回", upIcon, s.Palette.Text, func() {
			a.androidPlaybackBack(picking)
		})
		ui.Text("播放").Style(titleStyle)
	})
}

func androidWatchEpisode(detail *searchResult, index int) string {
	if len(detail.Episodes) <= 1 {
		return ""
	}
	return episodeLabel(detail, index)
}

type androidWatchChoices struct {
	episodes      *phoneEpisodeView
	sources       *ui.Signal[[]searchResult]
	status        *ui.Signal[string]
	searching     *ui.Signal[bool]
	findSources   func()
	autoSwitch    *androidRecoverySession
	selectEpisode func(int)
	chooseSource  func(searchResult)
}

func cinemaDrawer(open *ui.Signal[bool], label string, content func()) {
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		backdrop.OnClick(func() { open.Set(false) }).Style(s.Background(s.RGBA(0, 0, 0, .45)), s.Align(s.End), s.Justify(s.Center))
		panel.OnClick(func() {}).Label(label).Style(s.Width(380), s.MaxWidth(s.Fill), s.Height(s.Fill), s.Padding(12), s.Gap(8), s.Background(s.RGBA(16, 17, 22, .98))).Children(content)
	})
}

func (a *app) cinemaTools(detail *searchResult, index int, seekStep int64, open *ui.Signal[bool], tools, favorite func()) {
	cinemaDrawer(open, "播放工具", func() {
		ui.Row().Style(rowStyle).Children(func() {
			ui.Text("更多").Style(titleStyle, equalCellStyle)
			playbackIconButton("关闭更多", videoClose, videoInk, func() { open.Set(false) })
		})
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(func() {
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					ui.Button("详情").Style(touchStyle).OnClick(func() { open.Set(false); a.openDetail(detail.Source, detail.ID) })
					a.localSourceAction(detail)
					ui.Show(a.fullscreen, favorite)
					a.aiButton(detail, index+1)
				})
				help := ui.NewSignal(false)
				ui.Button("播放手势").Style(touchStyle).OnClick(func() { help.Set(!help.Peek()) })
				ui.Show(help, func() {
					ui.Column().Style(sectionStyle).Children(func() {
						for _, hint := range []string{
							"单击画面显示或隐藏控件",
							"双击中间播放或暂停",
							fmt.Sprintf("双击左侧快退、右侧快进 %d 秒", seekStep),
							"左右滑动预览进度，松手跳转",
							"左侧上下滑调亮度，右侧上下滑调音量",
							"播放时长按半秒进入 3 倍速，松手恢复",
						} {
							ui.Text(hint).Style(mutedStyle, s.FontSize(13))
						}
					})
				})
				tools()
				a.watchExtras(detail)
			})
		})
	})
}

func compactPlaybackMeta(values ...string) []string {
	var meta []string
	for _, value := range values {
		if value != "" && value != "unknown" {
			meta = append(meta, value)
		}
	}
	return meta
}

func watchChoiceTabs(detail *searchResult, sourceTab *ui.Signal[bool], choice androidWatchChoices) {
	if len(detail.Episodes) <= 1 {
		return
	}
	ui.Row().Style(rowStyle).Children(func() {
		ui.Button(fmt.Sprintf("选集 · %d 集", len(detail.Episodes))).Style(touchStyle, equalCellStyle).
			Disabled(func() bool { return !sourceTab.Get() }).OnClick(func() { sourceTab.Set(false) })
		ui.Button("换源").Style(touchStyle, equalCellStyle).
			Disabled(sourceTab).OnClick(func() {
			sourceTab.Set(true)
			if len(choice.sources.Peek()) == 0 || choice.status.Peek() != "" {
				choice.findSources()
			}
		})
	})
}

func watchChoiceBody(detail *searchResult, index int, sourceTab *ui.Signal[bool], choice androidWatchChoices) {
	ui.Show(sourceTab, func() {
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
				ui.Text("当前来源 · " + searchSource(*detail)).Style(mutedStyle)
				ui.Show(func() bool { return choice.status.Get() != "" }, func() {
					ui.Text(choice.status.Get).Role(ui.RoleStatus).Style(mutedStyle)
				})
				ui.Dynamic(func() {
					items := choice.sources.Get()
					if len(items) > 0 {
						ui.Textf("%d 个来源包含当前分集", len(items)).Style(mutedStyle)
					}
					for _, item := range items {
						ui.Button(searchSource(item)).Style(touchStyle, s.Width(s.Fill)).OnClick(func() { choice.chooseSource(item) })
					}
				})
				ui.Show(func() bool { return !choice.searching.Get() }, func() {
					ui.Button(func() string {
						if choice.status.Get() == "" && len(choice.sources.Get()) == 0 {
							return "查找其他来源"
						}
						return "重新查找"
					}).Style(touchStyle).OnClick(choice.findSources)
					if r := choice.autoSwitch; r != nil && !r.disabled {
						stopped := ui.NewSignal(false)
						ui.Show(func() bool { return !stopped.Get() }, func() {
							ui.Button("停止本次自动换源").Style(touchStyle).OnClick(func() {
								r.disabled = true
								r.previousSource = nil
								r.quiet()
								stopped.Set(true)
							})
						})
					}
				})
			})
		})
	}, func() {
		choice.episodes.render(detail, index, choice.selectEpisode, true)
	})
}

func episodeOrder(detail *searchResult, current int, open func(int), scroll bool) {
	newEpisodeView(detail, current).render(detail, current, open, scroll)
}

func (v *phoneEpisodeView) render(d *searchResult, current int, open func(int), scroll bool) {
	if v == nil {
		v = newEpisodeView(d, current)
	}
	if len(v.groups) == 0 {
		return
	}
	listMode := func() bool {
		mode := v.mode.Get()
		return mode == "list" || mode == "" && len(v.names.Get()) > 0
	}
	jump := ui.NewSignal(0)
	ui.Row().Style(rowStyle, s.Gap(4)).Children(func() {
		ui.Textf("共 %d 集", len(d.Episodes)).Style(equalCellStyle, mutedStyle, s.SingleLine(true), s.FontSize(12))
		if v.focus >= 0 && len(d.Episodes) > 12 {
			ui.Button("定位").Label("定位当前集").Style(s.Height(36), s.Padding(0, 8)).OnClick(func() {
				v.focusGroup(v.focus)
				jump.Set(jump.Peek() + 1)
			})
		}
		ui.Button(func() string {
			if listMode() {
				return "网格"
			}
			return "列表"
		}).Style(s.Height(36), s.Padding(0, 8)).OnClick(func() {
			if listMode() {
				v.mode.Set("grid")
			} else {
				v.mode.Set("list")
			}
		})
		ui.Button(func() string {
			if v.reverse.Get() {
				return "正序"
			}
			return "倒序"
		}).Style(s.Height(36), s.Padding(0, 8)).OnClick(func() { v.reverse.Set(!v.reverse.Peek()) })
	})
	if len(v.groups) > 1 {
		ui.Dynamic(func() {
			rev := v.reverse.Get()
			pos := ui.NewScrollState()
			strip := ui.Row().TrackScroll(pos).Role(ui.RoleScroll).Label("分集范围").Style(rowStyle, s.Overflow(s.ScrollX), s.Shrink(0))
			strip.Children(func() {
				for k := range v.groups {
					i := k
					if rev {
						i = len(v.groups) - 1 - k
					}
					active := func() bool { return i == v.group.Get() }
					b := ui.Button(v.groups[i].label).Style(s.Height(34), s.Shrink(0)).Disabled(active).OnClick(func() { v.group.Set(i) })
					ui.Effect(func() {
						if active() && pos.MaxX() > 0 {
							child, parent := b.Bounds(), strip.Bounds()
							pos.ScrollTo(ui.Untrack(pos.X)+child.X-parent.X-(parent.W-child.W)/2, 0)
						}
					})
				}
			})
		})
	}
	ui.Dynamic(func() {
		hidden := v.hidden.Get()
		indices := slices.DeleteFunc(slices.Clone(v.groups[v.group.Get()].indices), func(i int) bool { return hidden[i] })
		if len(indices) == 0 {
			ui.Text("本组分集已全部屏蔽").Style(mutedStyle)
			return
		}
		if v.reverse.Get() {
			slices.Reverse(indices)
		}
		names := v.names.Get()
		list := listMode()
		jump.Get()
		var focused ui.Element
		draw := func() {
			if !list {
				focused = v.episodeButtons(d, indices, current, open)
				return
			}
			for _, i := range indices {
				b := v.episodeCell(d, i, current, names, true, open)
				if i == v.focus {
					focused = b
				}
			}
		}
		if !scroll && len(indices) <= 12 {
			draw()
			return
		}
		pos := ui.NewScrollState()
		box := ui.ScrollView().TrackScroll(pos).Label("分集列表")
		if scroll {
			box.Style(scrollBodyStyle)
		} else {
			box.Style(s.Width(s.Fill), s.Height(296))
		}
		box.Children(func() { ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(draw) })
		// ScrollIntoView also moves the surrounding detail page. Track only the
		// inner viewport, after wrapping has produced the actual row heights.
		if slices.Contains(indices, v.focus) {
			ui.Effect(func() {
				if pos.MaxY() > 0 {
					child, parent := focused.Bounds(), box.Bounds()
					pos.ScrollTo(0, ui.Untrack(pos.Y)+child.Y-parent.Y-(parent.H-child.H)/2)
				}
			})
		}
	})
}

func androidEpisodeChoices(d *searchResult, current, start, end int, selectEpisode func(int)) {
	var indices []int
	for i := start; i < end; i++ {
		indices = append(indices, i)
	}
	v := newEpisodeView(d, current)
	v.episodeButtons(d, indices, current, selectEpisode)
}

func (v *phoneEpisodeView) episodeButtons(d *searchResult, indices []int, current int, selectEpisode func(int)) ui.Element {
	var focused ui.Element
	ui.Row().Style(s.Width(s.Fill), s.Wrap(true), s.Gap(12), s.Align(s.Start)).Children(func() {
		for _, i := range indices {
			b := v.episodeCell(d, i, current, nil, false, selectEpisode)
			if i == v.focus {
				focused = b
			}
		}
	})
	return focused
}

func (v *phoneEpisodeView) episodeCell(d *searchResult, i, current int, names map[int]string, list bool, selectEpisode func(int)) ui.Element {
	label := episodeLabel(d, i)
	display := compactEpisode(d, i)
	badge := ""
	if list {
		// Provider order can include trailers or run backwards. Use the
		// array index only for selection, never to override a known title.
		raw := rawEpisode(d, i)
		if strings.Contains(label, "://") {
			label = fmt.Sprintf("第 %d 集", i+1)
			if bonusEpisode(raw) {
				label = display
			}
		}
		display = label
		if name := strings.TrimSpace(names[i]); name != "" && !bonusEpisode(raw) {
			display = name
			badge = numberedEpisodeKey(raw)
			if strings.Contains(badge, "/") {
				badge = numberedEpisode(raw)
			}
			if raw == "" {
				badge = strconv.Itoa(i + 1)
			}
			label += " " + name
		}
	}
	active := i == current
	if active {
		label = "正在播放 " + label
	}
	b := ui.ButtonBase().Label(label).AccessSelected(func() bool { return active }).Style(s.Width(s.Fill), s.Height(44), s.Radius(8), s.Padding(0, 6), s.Justify(s.Center), s.Background(s.Palette.Background))
	if !list {
		width := 24
		for _, r := range display {
			if r > 127 {
				width += 14
			} else {
				width += 8
			}
		}
		b.Style(s.Width(max(40, width)), s.MaxWidth(s.Fill), s.Height(40), s.Shrink(0))
	}
	color := s.Palette.Text
	if active {
		b.Style(s.Background(s.Hex("#c91322")))
		color = videoInk
	} else {
		if v.resume(i) > 1 || current < 0 && v.focus == i {
			b.Style(s.Background(s.RGBA(255, 90, 101, .12)), s.BorderColor(videoAccent), s.BorderWidth(1))
		}
		b.OnClick(func() { selectEpisode(i) })
	}
	b.Children(func() {
		ui.Row().Style(rowStyle, s.Gap(6), s.Justify(s.Center)).Children(func() {
			if badge != "" {
				ui.Text(badge).Style(s.MinWidth(28), s.FontSize(12), s.Padding(5), s.Radius(6), s.TextAlign(s.Center), s.Background(s.RGBA(0, 0, 0, .12)), s.TextColor(color))
			}
			txt := ui.Text(display).Style(s.MaxWidth(s.Fill), s.MinWidth(0), s.FontSize(14), s.SingleLine(true), s.TextColor(color))
			if list {
				txt.Style(equalCellStyle)
				if pos := v.resume(i); !active && pos > 1 {
					ui.Text(clock(pos*1000)).Style(s.Shrink(0), s.FontSize(12), s.TextColor(videoAccent))
				}
			}
		})
	})
	return b
}

func (a *app) androidWatchPicker(detail *searchResult, index int, open, sourceTab *ui.Signal[bool], choice androidWatchChoices) {
	content := func(inline bool) {
		ui.Row().Style(rowStyle).Children(func() {
			if inline {
				ui.Text(func() string {
					if sourceTab.Get() {
						return "换源"
					}
					return "选集"
				}).Style(watchHeading, equalCellStyle)
			} else {
				ui.Text(strings.Join(compactPlaybackMeta(androidWatchEpisode(detail, index), searchSource(*detail)), " · ")).
					Style(s.Grow(1), s.MinWidth(0), s.SingleLine(true), s.FontWeight(s.Bold))
			}
			if !detail.short && choice.selectEpisode != nil {
				ui.Dynamic(func() {
					var hidden map[int]bool
					if choice.episodes != nil {
						hidden = choice.episodes.hidden.Get()
					}
					if previous := choice.episodes.previous(index, len(detail.Episodes), hidden); previous >= 0 {
						ui.Button("上一集").Style(touchStyle).OnClick(func() { choice.selectEpisode(previous) })
					}
				})
			}
			playbackIconButton("关闭选集与换源", videoClose, s.Palette.Text, func() { open.Set(false) })
		})
		if !inline {
			watchChoiceTabs(detail, sourceTab, choice)
		}
		watchChoiceBody(detail, index, sourceTab, choice)
	}
	body := func() { content(false) }
	if !detail.short {
		ui.Show(func() bool { return a.fullscreen.Get() || choice.episodes == nil }, func() {
			cinemaDrawer(open, "播放来源与分集", body)
		}, func() {
			ui.Show(open, func() {
				ui.Column().Label("播放来源与分集").Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0), s.Padding(8, 16, 16, 16), s.Gap(8), s.Background(s.Hex("#14171f"))).Children(func() { content(true) })
			})
		})
		return
	}
	ui.DialogBase(open, func(backdrop, panel ui.Element) {
		// Wait for a completed tap so an Android edge gesture closes only one layer.
		backdrop.OnClick(func() { open.Set(false) }).Style(s.Background(s.RGBA(0, 0, 0, .55)), s.Dynamic(func() s.Attr {
			if a.fullscreen.Get() {
				return s.Of(s.Align(s.End), s.Justify(s.Center))
			}
			return s.Of(s.Align(s.Center), s.Justify(s.End))
		}))
		panel.OnClick(func() {}).Label("播放来源与分集").Style(s.Gap(8), s.Padding(12), s.Background(s.Palette.Surface), s.Radius(12),
			s.Dynamic(func() s.Attr {
				if a.fullscreen.Get() {
					return s.Of(s.Width(340), s.MaxWidth(s.Fill), s.Height(s.Fill))
				}
				return s.Of(s.Width(s.Fill), s.Height(s.Percent(68)))
			})).Children(body)

	})
}
