package main

import (
	"context"
	"fmt"
	"runtime"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func libraryChrome(title string) androidPlayback {
	return androidPlayback{title: title, subtitles: ui.NewSignalFunc([]subtitleCue(nil), nil), subtitleDelay: ui.NewSignal(int64(0))}
}

func (a *app) libraryTracks(chrome androidPlayback, tracks []tvSubtitle) {
	if runtime.GOOS == "android" {
		a.audioButton()
	}
	a.projectionTools(chrome.subtitles, chrome.subtitleDelay, nil, &searchResult{Title: chrome.title, tvSubtitles: tracks}, 0)
}

func (a *app) driveTrackControls(chrome androidPlayback) {
	expanded := ui.NewSignal(false)
	ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
		label := "字幕设置"
		if runtime.GOOS == "android" {
			label = "音轨与字幕"
		}
		ui.Button(label).Style(touchStyle).OnClick(func() { expanded.Set(!expanded.Peek()) })
		ui.Show(expanded, func() {
			ui.ScrollView().Style(s.Width(s.Fill), s.MaxHeight(175)).Children(func() {
				ui.Column().Style(s.Width(s.Fill), s.Gap(6)).Children(func() { a.libraryTracks(chrome, nil) })
			})
		})
	})
}

// The menu uses only the current parser's verified candidates. Manual choices
// may revisit a quality, while automatic retries skip every attempted URL.
func (m *vodManager) qualityButtons(session *vodRecovery, video *ui.Signal[*libraryPlayback]) {
	r := session.resolver
	if r == nil || len(r.choices) < 2 {
		return
	}
	t := m.task
	ui.Text("清晰度").Style(titleStyle)
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for i, q := range r.choices {
			label := firstNonempty(q.Name, fmt.Sprintf("线路 %d", i+1))
			current := q.URL == r.selected
			if current {
				label += "  ✓"
			}
			ui.Button(label).Style(touchStyle).Disabled(func() bool { return current || t.busy.Get() }).OnClick(func() {
				base := t.a.api.base
				m.run(androidSourceTimeout, func(ctx context.Context) (func(), error) {
					next, err := r.selectQuality(ctx, m.profile, q.URL, base)
					if err != nil {
						return nil, err
					}
					return func() {
						if ctx.Err() != nil {
							return
						}
						r.markSelected(q.URL, session.seen)
						video.Set(next)
					}, nil
				})
			})
		}
	})
}
