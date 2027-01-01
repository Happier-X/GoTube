package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPictureOrientationChoices(t *testing.T) {
	for _, size := range [][2]float32{{320, 640}, {640, 320}, {1024, 768}} {
		checkPicturePanel(t, size[0], size[1])
	}
}

func checkPicturePanel(t *testing.T, width, height float32) {
	t.Helper()
	open := ui.NewSignal(true)
	current := ui.NewSignal(pictureOrientation{Mirror: "none"})
	tt := newTestUI(t, func() {
		ui.Dialog(open, func(panel ui.Element) {
			picturePanel(panel, open, current, (&app{}).task(), func(p *pictureOrientation) { current.Set(*p) })
		})
	}, width, height)
	defer tt.Close()
	for _, step := range []struct {
		label string
		want  pictureOrientation
	}{
		{"顺时针 90°", pictureOrientation{90, "none"}},
		{"水平镜像", pictureOrientation{90, "horizontal"}},
		{"逆时针 90°", pictureOrientation{270, "horizontal"}},
		{"垂直镜像", pictureOrientation{270, "vertical"}},
		{"默认方向", pictureOrientation{0, "vertical"}},
		{"旋转 180°", pictureOrientation{180, "vertical"}},
		{"恢复默认画面", pictureOrientation{0, "none"}},
	} {
		r, ok := tt.Find(step.label)
		if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > width || r.Y+r.H > height {
			t.Fatalf("%gx%g: %s out of bounds: %+v", width, height, step.label, r)
		}
		if err := tt.Click(step.label); err != nil || current.Peek() != step.want {
			t.Fatalf("%s: %v, got %+v, want %+v", step.label, err, current.Peek(), step.want)
		}
	}
	if err := tt.Click("完成"); err != nil || open.Peek() {
		t.Fatalf("%gx%g: close dialog: %v", width, height, err)
	}
}
