package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestCatalogPhoneLayout(t *testing.T) {
	for _, width := range []int{320, 390, 768} {
		data := doubanInfo{Title: "山海之间的漫长旅程", Year: "2026", Original: "A Journey Between the Mountains and the Sea", Genres: []string{"奇幻", "冒险"}, EpisodeCount: 12, Directors: []doubanPerson{{Name: "林海"}}}
		desc := strings.Repeat("在海边长大的少年，踏上了一段寻找故乡的旅途。", 6)
		expanded := ui.NewSignal(false)
		tt := ui.NewTester(func() {
			ui.Current().SetTheme(ui.DarkTheme().WithAccent(s.Hex("#ff5a65")))
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(12)).Children(func() {
				catalogHeader(data.Title, "", data.Year, "", "", &data)
				ui.Text("正在匹配片源…")
				catalogSynopsis(desc, expanded)
				catalogCredits(&data)
			})
		}, float32(width), 844)
		tt.Advance(time.Second)
		capturePhone(t, tt, fmt.Sprintf("catalog-detail-%d", width))
		for _, label := range []string{data.Title, "共 12 集", "正在匹配片源…", "导演  林海"} {
			r, ok := tt.Find(label)
			if !ok || r.X < 0 || r.X+r.W > float32(width)+1 || r.Y+r.H > 844 {
				t.Errorf("%d %s %+v", width, label, r)
			}
		}
		for _, want := range []bool{true, false} {
			if err := tt.Click("切换简介"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(time.Second)
			if tt.HasText(desc) != want {
				t.Fatal(tt.Texts())
			}
		}
		tt.Close()
	}
}

func TestCatalogSourceSelection(t *testing.T) {
	current := searchResult{Title: "山海·之间", Year: "2026", Source: "a", ID: "a1", Episodes: []string{"first"}}
	alt := current
	alt.Source, alt.ID, alt.Title = "b", "b1", "山海之间"
	old := alt
	old.Source, old.Year = "c", "2020"
	empty := alt
	empty.Source, empty.Episodes = "d", nil
	chosen := ""
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill)).Children(func() {
			sourceChoices(&current, []searchResult{current, old, empty, alt}, func(s searchResult) { chosen = s.ID })
		})
	}, 320, 640)
	defer tt.Close()
	tt.Advance(time.Second)
	if tt.HasText("c") || tt.HasText("d") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("b"); err != nil || chosen != "b1" {
		t.Fatalf("%v %s", err, chosen)
	}
}
