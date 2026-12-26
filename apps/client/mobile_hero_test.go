package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMobileHeroSources(t *testing.T) {
	var feed trendingResponse
	if err := json.Unmarshal([]byte(`{"source":"Douban","list":[{"title":"横幅","id":"123","backdrop_path":"https://images.example/scene.jpg","release_date":"2026-01-01","vote_average":8.4},{"title":"竖图","poster_path":"a","backdrop_path":"a"}]}`), &feed); err != nil {
		t.Fatal(err)
	}
	got := feed.banners("")
	if len(got) != 1 || got[0].doubanID != "123" || got[0].year != "2026" {
		t.Fatalf("%+v", got)
	}
	feed.Source = "TMDB"
	feed.List[0].Backdrop = "/wide.jpg"
	got = feed.banners("https://image.example/")
	if got[0].doubanID != "" || got[0].backdrop != "https://image.example/t/p/w1280/wide.jpg" {
		t.Fatal(got)
	}
}

func TestMobileCinemaHome(t *testing.T) {
	for _, width := range []int{320, 390, 768} {
		client := newAPIClient("https://site.example", "")
		client.homeBanners = []homeBanner{{title: "山海之间", meta: "★ 8.4   ·   2026   ·   剧情", doubanID: "123"}, {title: "第二部", doubanID: "456"}}
		client.bannerTime = time.Now()
		client.homeFeeds = map[string]homeFeedCache{}
		for _, section := range androidHomeSections {
			client.homeFeeds[section.id] = homeFeedCache{[]homeHotEntry{{kind: section.id, rec: recommendation{Title: section.title, Year: "2026", Rate: "8.4"}}}, time.Now()}
		}
		a := &app{api: client, router: ui.NewRouter("/"), mobileConfig: ui.NewSignal(androidHomeConfig{}), notice: ui.NewSignal("")}
		tt := ui.NewTester(func() {
			theme := ui.DarkTheme().WithAccent(s.Hex("#ff5a65"))
			theme.Background = s.Hex("#0a0b0e")
			theme.Surface = s.Hex("#14171f")
			ui.Current().SetTheme(theme)
			a.androidHomePage()
		}, float32(width), 844)
		tt.Advance(time.Second)
		capturePhone(t, tt, fmt.Sprintf("native-home-%d", width))
		first, ok := tt.Find("电视剧热播")
		third, found := tt.Find("综艺热播")
		if !ok || !found || first.Y != third.Y || third.X <= first.X+first.W || third.X+third.W > float32(width)+1 {
			t.Errorf("width=%d expected three columns, first=%+v third=%+v", width, first, third)
		}
		for _, name := range []string{"搜索", "推荐", "查看详情", "热播推荐"} {
			rect, ok := tt.Find(name)
			if !ok || rect.X < 0 || rect.X+rect.W > float32(width)+1 || rect.Y > 520 {
				t.Errorf("width=%d %s %+v", width, name, rect)
			}
		}
		for i, name := range []string{"首页", "我的", "设置"} {
			rect, ok := tt.Find(name)
			if !ok || rect.Y != 784 || rect.H != 60 || rect.X < float32(i*width/3)-1 || rect.X+rect.W > float32((i+1)*width/3)+2 {
				t.Errorf("%d %s %+v", width, name, rect)
			}
		}
		tt.Advance(8 * time.Second)
		if !tt.HasText("第二部") {
			t.Error(tt.Texts())
		}
		if err := tt.Click("查看详情"); err != nil || a.router.Path() != "/detail/douban/456" {
			t.Errorf("%v %s", err, a.router.Path())
		}
		tt.Close()
	}
}

func TestMobileChannelHeader(t *testing.T) {
	sort := ui.NewSignal("U")
	tt := ui.NewTester(func() {
		ui.Column().Style(s.Width(s.Fill), s.Padding(16)).Children(func() {
			channelHeader("电视剧", sort)
		})
	}, 320, 640)
	defer tt.Close()
	tt.Advance(time.Second)
	title, ok := tt.Find("电视剧")
	first, found := tt.Find("最热")
	last, visible := tt.Find("高分")
	if !ok || !found || !visible || title.X+title.W > first.X || last.X+last.W > 305 || title.Y >= last.Y+last.H {
		t.Fatalf("channel layout: %+v %+v %+v", title, first, last)
	}
	if err := tt.Click("最新"); err != nil || sort.Peek() != "R" {
		t.Fatalf("sort: %v %s", err, sort.Peek())
	}
}
