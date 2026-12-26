package main

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *app) epg(source, id string) {
	if id == "" {
		return
	}
	type program struct{ Start, End, Title string }
	reload := ui.NewSignal(0)
	ui.Text("节目单").Style(titleStyle)
	ui.ScrollView().Style(scrollBodyStyle).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
			ui.Dynamic(func() {
				reload.Get()
				listPage(a, func(ctx context.Context, c *apiClient) ([]program, error) {
					out, err := requestJSON[struct{ Data struct{ Programs []program } }](ctx, c, "/api/live/epg?"+url.Values{"source": {source}, "tvgId": {id}}.Encode())
					return out.Data.Programs, err
				}, func() { reload.Set(reload.Peek() + 1) }, func(items []program) {
					for _, v := range items {
						ui.Column().Style(sectionStyle).Children(func() { ui.Text(v.Title); ui.Text(v.Start + " – " + v.End).Style(mutedStyle) })
					}
				})
			})
		})
	})
}

func shareableStream(site, raw string) bool {
	u, err := url.Parse(raw)
	base, e := url.Parse(site)
	if err != nil || e != nil || base.Hostname() == "" || u.Scheme != "https" || !isAllowedPlaybackURL(raw) || u.Fragment != "" || strings.Contains(raw, "\\") || strings.EqualFold(u.Hostname(), base.Hostname()) || privateHost(u.Hostname()) || !strings.Contains(u.Hostname(), ".") {
		return false
	}
	for k := range u.Query() {
		switch strings.ToLower(k) {
		case "auth", "cookie", "authorization":
			return false
		}
	}
	return true
}

func (a *app) externalStream(raw string, flv bool) {
	if shareableStream(a.api.base, raw) {
		ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
			t := a.task()
			confirm := ui.NewSignal(false)
			ui.Button("用其他播放器打开").Style(touchStyle).Disabled(t.busy).OnClick(func() { confirm.Set(true) })
			ui.AlertDialog(confirm, "打开直播", "所选应用将获得临时直播地址。请选择可信的播放器。", ui.AlertButton{Label: "取消"}, ui.AlertButton{Label: "选择播放器", OnClick: func() {
				t.busy.Set(true)
				ctx, cancel := context.WithTimeout(t.ctx, 8*time.Second)
				a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
					err := mygo.Native(moonAndroidPlugin).Call(ctx, "openLive", map[string]any{"url": raw, "flv": flv}, nil)
					return func() {
						t.busy.Set(false)
						if err != nil {
							t.status.Set("无法打开系统播放器选择器")
						}
					}
				})
			}})
			t.feedback()
		})
	}
}
