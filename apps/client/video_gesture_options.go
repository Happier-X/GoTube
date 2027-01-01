package main

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

type pictureOptions struct {
	SinglePause       bool              `json:"single_pause,omitempty"`
	DisableDoubleSeek bool              `json:"disable_double_seek,omitempty"`
	Landscape         [3]landscapeSwipe `json:"landscape,omitzero"`
}

type landscapeSwipe string

const (
	swipeDefault landscapeSwipe = ""
	swipeLight   landscapeSwipe = "brightness"
	swipeVolume  landscapeSwipe = "volume"
	swipeStep    landscapeSwipe = "step"
	swipeNone    landscapeSwipe = "none"
)

var swipeChoices = []landscapeSwipe{swipeDefault, swipeLight, swipeVolume, swipeStep, swipeNone}
var stripLabels = [...]string{"左侧", "中间", "右侧"}

func (s landscapeSwipe) label() string {
	switch s {
	case swipeLight:
		return "调亮度"
	case swipeVolume:
		return "调音量"
	case swipeStep:
		return "下滑退出全屏"
	case swipeNone:
		return "无效果"
	}
	return "默认"
}

func (p pictureOptions) resolved(strip int) landscapeSwipe {
	s := p.Landscape[strip]
	if s == swipeDefault || !slices.Contains(swipeChoices, s) {
		return [...]landscapeSwipe{swipeLight, swipeStep, swipeVolume}[strip]
	}
	return s
}

func (p pictureOptions) hints() []string {
	hints := []string{"单击显示或隐藏控件，双击播放或暂停"}
	if p.SinglePause {
		hints[0] = "单击播放或暂停"
	}
	if !p.DisableDoubleSeek {
		hints = append(hints, "双击左侧快退、右侧快进 10 秒")
	}
	var strips []string
	for i, label := range stripLabels {
		strips = append(strips, label+p.resolved(i).label())
	}
	return append(hints, "左右滑动预览进度，松手跳转",
		"非全屏中间上滑进入全屏，下滑返回",
		"横屏全屏上下滑动 · "+strings.Join(strips, "，"),
		"播放时长按 0.3 秒进入 2 倍速，松手恢复")
}

func picturePreferences(p pictureOptions, save func(func(*settings)) bool) {
	single := ui.NewSignal(p.SinglePause)
	ui.Button(func() string {
		if single.Get() {
			return "暂停手势 · 单击"
		}
		return "暂停手势 · 双击"
	}).Style(touchStyle).OnClick(func() {
		next := !single.Peek()
		if save(func(p *settings) { p.Gestures.SinglePause = next }) {
			single.Set(next)
		}
	})
	disabled := ui.NewSignal(p.DisableDoubleSeek)
	ui.Button(func() string {
		if disabled.Get() {
			return "双击快进/后退 · 关"
		}
		return "双击快进/后退 · 10 秒"
	}).Style(touchStyle).OnClick(func() {
		next := !disabled.Peek()
		if save(func(p *settings) { p.Gestures.DisableDoubleSeek = next }) {
			disabled.Set(next)
		}
	})
	ui.Text("长视频横屏全屏时，点按下方选项切换各区域的上下滑动操作。").Style(mutedStyle)
	for i, label := range stripLabels {
		value := ui.NewSignal(p.Landscape[i])
		ui.Button(func() string {
			return "横屏" + label + "上下滑动 · " + value.Get().label()
		}).Style(touchStyle).OnClick(func() {
			next := swipeChoices[(slices.Index(swipeChoices, value.Peek())+1)%len(swipeChoices)]
			if save(func(p *settings) { p.Gestures.Landscape[i] = next }) {
				value.Set(next)
			}
		})
	}
}
