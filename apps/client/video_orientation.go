package main

import (
	"context"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pictureOrientation struct {
	Rotation int
	Mirror   string
}

func (a *app) pictureDialog(open *ui.Signal[bool], id int) {
	task := a.task()
	current := ui.NewSignal(pictureOrientation{})
	request := func(next *pictureOrientation) {
		if task.busy.Peek() {
			return
		}
		task.busy.Set(true)
		task.status.Set("")
		args := map[string]any{"id": id, "op": "videoOrientation"}
		if next != nil {
			args["rotation"], args["mirror"] = next.Rotation, next.Mirror
		}
		ctx, cancel := context.WithTimeout(task.ctx, 3*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
			var result pictureOrientation
			err := mygo.Native(moonAndroidPlugin).Call(ctx, "boxCommand", args, &result)
			return func() {
				task.busy.Set(false)
				if err != nil {
					task.status.Set("画面方向设置失败，请重试")
					return
				}
				current.Set(result)
			}
		})
	}
	ui.Watch(open.Get, func(shown, _ bool) {
		if shown {
			request(nil)
		}
	})
	ui.Dialog(open, func(panel ui.Element) {
		picturePanel(panel, open, current, task, request)
	})
}

func picturePanel(panel ui.Element, open *ui.Signal[bool], current *ui.Signal[pictureOrientation], task mobileTask, request func(*pictureOrientation)) {
	panel.Children(func() {
		ui.Text("画面方向").Style(titleStyle)
		pictureChoices(current, task.busy, func(next pictureOrientation) { request(&next) })
		ui.Show(func() bool { return task.status.Get() != "" }, func() {
			ui.Button(task.status).Style(touchStyle).OnClick(func() { request(nil) })
		})
		ui.Button("完成").Style(touchStyle).OnClick(func() { open.Set(false) })
	})
}

func pictureChoices(current *ui.Signal[pictureOrientation], busy *ui.Signal[bool], apply func(pictureOrientation)) {
	choice := func(label string, change func(pictureOrientation) pictureOrientation) {
		ui.Button(label).Style(touchStyle).Disabled(func() bool {
			p := current.Get()
			return busy.Get() || p.Mirror == "" || p == change(p)
		}).OnClick(func() { apply(change(current.Peek())) })
	}
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for i, label := range []string{"默认方向", "顺时针 90°", "旋转 180°", "逆时针 90°"} {
			choice(label, func(p pictureOrientation) pictureOrientation { p.Rotation = i * 90; return p })
		}
	})
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for i, label := range []string{"不镜像", "水平镜像", "垂直镜像"} {
			choice(label, func(p pictureOrientation) pictureOrientation {
				p.Mirror = []string{"none", "horizontal", "vertical"}[i]
				return p
			})
		}
	})
	choice("恢复默认画面", func(pictureOrientation) pictureOrientation { return pictureOrientation{Mirror: "none"} })
}
