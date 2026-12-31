package main

import (
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// The film page owns the timer. Recreating a player for a quality change,
// fallback or automatic advance must not reset a wall-clock deadline.
type vodSleep struct {
	status           *ui.Signal[string]
	timer            *time.Timer
	generation       uint64
	endOnly, expired bool
	current          func() *episodeQuality
	post             func(func())
}

func newVODSleep(current func() *episodeQuality) *vodSleep {
	view := ui.Current()
	v := &vodSleep{status: ui.NewSignal("定时暂停"), current: current, post: func(fn func()) { view.Post(fn) }}
	ui.OnCleanup(v.stop)
	return v
}

func (v *vodSleep) stop() {
	v.generation++
	if v.timer != nil {
		v.timer.Stop()
		v.timer = nil
	}
	v.endOnly, v.expired = false, false
}

func (v *vodSleep) cancel() {
	v.stop()
	v.status.Set("定时暂停")
}

func (v *vodSleep) changeEpisode() {
	if v.endOnly || v.expired {
		v.cancel()
	}
}

func (v *vodSleep) set(minutes int) {
	v.stop()
	if minutes == 0 {
		v.endOnly = true
		v.status.Set("播完本集停止")
		return
	}
	wait := time.Duration(minutes) * time.Minute
	v.status.Set("定时暂停 · " + time.Now().Add(wait).Format("15:04"))
	id := v.generation
	v.timer = time.AfterFunc(wait, func() { v.post(func() { v.expire(id) }) })
}

func (v *vodSleep) expire(id uint64) {
	if id != v.generation || v.timer == nil {
		return
	}
	v.stop()
	v.expired = true
	v.status.Set("定时已结束")
	if q := v.current(); q != nil {
		if q.pauseLocal != nil {
			q.pauseLocal()
		} else {
			q.play.Set(false)
		}
	}
}

func (v *vodSleep) atEnd(first bool) bool {
	if first && v.endOnly {
		v.stop()
		v.status.Set("已播完本集")
		return true
	}
	return v.expired
}

func (v *vodSleep) panel() {
	open := ui.NewSignal(false)
	ui.Button(v.status).Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		ui.Text("仅控制本机内置播放器。定时跨集生效，返回选集后取消。").Style(mutedStyle)
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			for _, minutes := range []int{15, 30, 45, 60, 90, 120} {
				ui.Button(fmt.Sprintf("%d 分钟", minutes)).Style(touchStyle).OnClick(func() { v.set(minutes); open.Set(false) })
			}
			ui.Button("播完本集停止").Style(touchStyle).OnClick(func() { v.set(0); open.Set(false) })
			ui.Button("取消定时").Style(touchStyle).OnClick(func() { v.cancel(); open.Set(false) })
		})
	})
}
