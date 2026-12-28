package main

import (
	"encoding/json"
	"fmt"
	"image"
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
	feed.List[0].Poster = "/poster.jpg"
	got = feed.banners("https://image.example/")
	if got[0].doubanID != "" || got[0].backdrop != "https://image.example/t/p/w1280/wide.jpg" || got[0].poster != "https://image.example/t/p/w342/poster.jpg" {
		t.Fatal(got)
	}
}

func TestBannerPrefetch(t *testing.T) {
	items := []homeBanner{{backdrop: "first"}, {backdrop: "second"}, {backdrop: "third"}}
	visible := ui.NewSignal(false)
	slide := ui.NewSignal(0)
	loaded := ui.NewSignal[ui.ImageSource](nil)
	bitmap := ui.NewBitmap(image.NewRGBA(image.Rect(0, 0, 2, 2)))
	var requests []string
	tt := newTestUI(t, func() {
		ui.Dynamic(func() {
			ui.Text(items[slide.Get()].backdrop)
			rotateBanner(items, slide, visible, func(url string) ui.Reader[ui.ImageSource] {
				requests = append(requests, url)
				if url == "second" {
					return loaded
				}
				return ui.NewSignal[ui.ImageSource](bitmap)
			})
		})
	}, 390, 844)
	defer tt.Close()
	tt.Advance(20 * time.Second)
	visible.Set(true)
	tt.Advance(4 * time.Second)
	if len(requests) != 0 {
		t.Fatal("prefetched offscreen or too soon", requests)
	}
	tt.Advance(5 * time.Second)
	if len(requests) != 1 || requests[0] != "second" || !tt.HasText("first") {
		t.Fatal("changed before the image was ready", requests, tt.Texts())
	}
	visible.Set(false)
	tt.Advance(time.Second)
	loaded.Set(bitmap)
	tt.Advance(15 * time.Second)
	if len(requests) != 1 || !tt.HasText("first") {
		t.Fatal("continued offscreen", requests, tt.Texts())
	}
	visible.Set(true)
	tt.Advance(7 * time.Second)
	if !tt.HasText("first") {
		t.Fatal("advanced too early", tt.Texts())
	}
	tt.Advance(2 * time.Second)
	if !tt.HasText("second") {
		t.Fatal("did not resume", requests, tt.Texts())
	}
	loaded.Set(nil)
	tt.Advance(16 * time.Second)
	if !tt.HasText("first") {
		t.Fatal("failed to wrap", requests, tt.Texts())
	}
	tt.Advance(14 * time.Second)
	if !tt.HasText("third") {
		t.Fatal("did not skip stalled image", requests, tt.Texts())
	}
}

func TestHomeWallUpdates(t *testing.T) {
	buckets := make([][]homeHotEntry, 6)
	hot := ui.NewSignalFunc([]homeHotEntry(nil), nil)
	var update func(int, []homeHotEntry)
	tt := newTestUI(t, func() {
		update = homeWallUpdates(buckets, hot)
	}, 390, 844)
	defer tt.Close()
	entries := func(i int) []homeHotEntry {
		return []homeHotEntry{{kind: "tv", rec: recommendation{Title: fmt.Sprint(i)}}}
	}
	update(3, entries(3))
	if list := hot.Peek(); len(list) != 1 || list[0].rec.Title != "3" {
		t.Fatal("first result delayed")
	}
	for _, i := range []int{5, 1, 4, 0, 2} {
		update(i, entries(i))
	}
	if len(hot.Peek()) != 1 {
		t.Fatal("burst was not grouped")
	}
	tt.Advance(100 * time.Millisecond)
	list := hot.Peek()
	if len(list) != 6 || list[0].rec.Title != "0" || list[5].rec.Title != "5" {
		t.Fatal("lost or reordered entries", list)
	}
	update(2, entries(2))
	tt.Advance(100 * time.Millisecond)
	if &list[0] != &hot.Peek()[0] {
		t.Fatal("unchanged results rebuilt the grid")
	}
	update(2, entries(20))
	tt.Advance(100 * time.Millisecond)
	if hot.Peek()[2].rec.Title != "20" {
		t.Fatal("late change did not refresh")
	}
}

func TestMobileCinemaHome(t *testing.T) {
	for _, width := range []int{320, 390, 768} {
		client := newAPIClient("https://site.example", "")
		client.homeBanners = []homeBanner{{title: "山海之间", meta: "★ 8.4   ·   2026   ·   剧情", doubanID: "123"}, {title: "第二部", doubanID: "456"}}
		client.bannerTime = time.Now()
		client.homeFeeds = map[string]homeFeedCache{}
		for _, section := range androidHomeSections {
			entries := []homeHotEntry{{kind: section.id, rec: recommendation{Title: section.title, Year: "2026", Rate: "8.4"}}}
			for n := 2; n <= 12; n++ {
				entries = append(entries, homeHotEntry{kind: section.id, rec: recommendation{Title: fmt.Sprintf("%s %d", section.title, n)}})
			}
			client.homeFeeds[section.id] = homeFeedCache{entries, time.Now()}
		}
		a := &app{api: client, router: ui.NewRouter("/"), mobileConfig: ui.NewSignal(androidHomeConfig{}), notice: ui.NewSignal("")}
		tt := newTestUI(t, func() {
			theme := ui.DarkTheme().WithAccent(s.Hex("#ff5a65"))
			theme.Background = s.Hex("#0a0b0e")
			theme.Surface = s.Hex("#14171f")
			ui.Current().SetTheme(theme)
			a.androidHomePage()
		}, float32(width), 844)
		tt.Advance(time.Second)
		capturePhone(t, tt, fmt.Sprintf("native-home-%d", width))
		checkUIBindings(t, tt)
		first, ok := tt.Find("电视剧热播")
		third, found := tt.Find("综艺热播")
		if !ok || !found || first.Y != third.Y || third.X <= first.X+first.W || third.X+third.W > float32(width)+1 {
			t.Errorf("width=%d expected three columns, first=%+v third=%+v", width, first, third)
		}
		for _, name := range []string{"搜索", "推荐", "播放推荐影片", "热播推荐"} {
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
		if err := tt.Click("播放推荐影片"); err != nil || a.router.Path() != "/detail/douban/456" {
			t.Errorf("%v %s", err, a.router.Path())
		}
		tt.Close()
	}
}

func TestMobileChannelHeader(t *testing.T) {
	sort := ui.NewSignal("U")
	tt := newTestUI(t, func() {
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
