package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestVODSleep(t *testing.T) {
	q := &episodeQuality{play: ui.NewSignal(true)}
	var sleep *vodSleep
	tt := newTestUI(t, func() {
		sleep = newVODSleep(func() *episodeQuality { return q })
		ui.Column().Children(sleep.panel)
	}, 680, 520)
	defer tt.Close()
	click := func(name string) {
		if err := tt.Click(name); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Advance(time.Second)
	}
	click("定时暂停")
	click("播完本集停止")
	if sleep.atEnd(false) || !sleep.atEnd(true) || sleep.atEnd(true) {
		t.Fatal("end must block a single automatic advance")
	}
	click("已播完本集")
	click("15 分钟")
	id := sleep.generation
	click(sleep.status.Peek())
	click("取消定时")
	sleep.expire(id)
	if !q.play.Peek() {
		t.Fatal("canceled timer paused playback")
	}
	sleep.set(45)
	id = sleep.generation
	sleep.changeEpisode()
	paused := 0
	q = &episodeQuality{play: ui.NewSignal(true), pauseLocal: func() { paused++ }}
	sleep.expire(id)
	sleep.expire(id)
	if paused != 1 || !sleep.atEnd(true) {
		t.Fatal("deadline did not follow current player")
	}
	sleep.changeEpisode()
	if sleep.expired {
		t.Fatal("manual episode inherited expiration")
	}
	sleep.set(30)
	id = sleep.generation
	sleep.stop()
	sleep.expire(id)
	if paused != 1 {
		t.Fatal("disposed timer fired")
	}
}
