package main

import (
	"fmt"
	"log"
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Keep the latest volume for a reloaded WebView. The current document
// ignores its already processed ID. Caller holds p.mu.
func (p *platformPlayer) acknowledge(id uint64) {
	p.pending = slices.DeleteFunc(p.pending, func(cmd playerCommand) bool {
		return cmd.ID <= id && cmd.Name != "volume"
	})
}

func (p *platformPlayer) bindVolume(store sessionStore) func() {
	prefs := store.loadSettings()
	last := prefs.WindowsVolume
	if last <= 0 || last > 100 {
		last = 100
	}
	level := last
	if prefs.WindowsMuted {
		level = 0
	}
	value := ui.NewSignal(float64(level))
	p.command("volume", value.Peek()/100)

	// Coalesce drag updates, flushing before the next episode mounts.
	ctx := ui.Current()
	var timer *time.Timer
	var revision int
	flush := func() {
		if timer == nil {
			return
		}
		timer.Stop()
		timer = nil
		current := store.loadSettings()
		current.WindowsVolume, current.WindowsMuted = last, value.Peek() == 0
		if err := store.saveSettings(current); err != nil {
			log.Printf("保存播放器音量失败：%v", err)
		}
	}
	ui.OnCleanup(flush)
	change := func() {
		if value.Peek() > 0 {
			last = int(value.Peek())
		}
		p.command("volume", value.Peek()/100)
		if timer != nil {
			timer.Stop()
		}
		revision++
		id := revision
		timer = time.AfterFunc(200*time.Millisecond, func() {
			ctx.Post(func() {
				if revision == id {
					flush()
				}
			})
		})
	}
	return func() {
		if p.nativeView != nil {
			ui.Show(p.nativeView.Get, func() {
				ui.Button("切换至兼容播放").Style(touchStyle).OnClick(p.useWeb)
			})
		}
		ui.Row().Style(rowStyle).Children(func() {
			ui.Button(func() string {
				if value.Get() == 0 {
					return "恢复音量"
				}
				return "静音"
			}).Style(touchStyle, s.MinWidth(88)).OnClick(func() {
				if value.Peek() == 0 {
					value.Set(float64(last))
				} else {
					value.Set(0)
				}
				change()
			})
			ui.StepSlider(value, 0, 100, 1).Label("播放器音量").Style(s.Width(112)).OnChange(change)
			ui.Text(func() string { return fmt.Sprintf("%.0f%%", value.Get()) }).Style(s.Width(48))
		})
	}
}
