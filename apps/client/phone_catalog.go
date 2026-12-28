package main

import (
	"context"

	"net/url"
	"slices"
	"strconv"
	"strings"

	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func categoryStrip(name string, labels []string, selected *ui.Signal[string]) {
	ui.Text(name).Style(mutedStyle, s.FontSize(12))
	ui.Row().Role(ui.RoleScroll).Label(name+"选项").Style(s.Width(s.Fill), s.Overflow(s.ScrollX)).Children(func() {
		ui.Row().Style(s.Shrink(0), s.Padding(2), s.Radius(20), s.Background(s.Palette.Background)).Children(func() {
			for _, label := range labels {
				active := func() bool { return selected.Get() == label }
				button := ui.ButtonBase().Label(name+" "+label).AccessSelected(active).Style(s.Shrink(0), s.Radius(18), s.Height(24), s.Justify(s.Center), s.Padding(0, 8), s.Dynamic(func() s.Attr {
					if active() {
						return s.Of(s.Background(s.Palette.Surface), s.TextColor(s.Palette.Accent))
					}
					return mutedStyle
				})).OnClick(func() { selected.Set(label) }).Children(func() { ui.Text(label).Style(s.FontSize(12), s.SingleLine(true)) })
				ui.Effect(func() {
					if active() {
						button.ScrollIntoView(ui.ScrollIntoViewOptions{})
					}
				})
			}
		})
	})
}

func channelWords(value string) []string { return strings.Fields(value) }

func channelGenres(mode string) []string {
	switch mode {
	case "movie":
		return append([]string{"全部"}, channelWords("剧情 喜剧 爱情 动作 科幻 悬疑 犯罪 惊悚 恐怖 冒险 奇幻 动画 战争 历史 传记 音乐 歌舞 武侠 古装 灾难 西部 家庭 儿童 运动 青春 校园 文艺 纪录片 短片 黑色幽默 公路 警匪 黑帮 功夫 谍战 特工 间谍 推理 侦探 烧脑 反转 心理 人性 社会 现实 女性 励志 治愈 温情 亲情 友情 成长 浪漫 搞笑 魔幻 史诗 神话 超级英雄 漫威 DC 迪士尼 皮克斯 吉卜力 丧尸 吸血鬼 怪物 灵异 外星人 机器人 人工智能 太空 末日 赛博朋克 穿越 恐龙 复仇 监狱 越狱 律政 政治 宗教 军事 二战 抗战 赛车 美食 旅行 艺术 戏曲 默片 cult 黑色电影 独立电影 小说改编 真实事件改编 经典 都市 农村 职场 医疗 年代 宫廷")...)
	case "anime":
		return append([]string{"全部"}, channelWords("热血 冒险 搞笑 恋爱 校园 日常 治愈 奇幻 科幻 悬疑 推理 战斗 动作 机甲 机器人 运动 竞技 音乐 偶像 魔法 魔幻 穿越 历史 战争 神话 武侠 玄幻 修仙 仙侠 古风 国风 青春 励志 成长 少女 百合 耽美 萌 喜剧 爱情 家庭 儿童 少儿 亲子 童话 动物 科普 感人 温情 催泪 致郁 恐怖 惊悚 犯罪 侦探 吸血鬼 妖怪 忍者 超能力 赛博朋克 太空 游戏 特摄 漫画改编 游戏改编 原创 泡面番 OVA 定格动画 3D 迪士尼 皮克斯 吉卜力 梦工厂 漫威 DC 高达 柯南 哆啦A梦 黑色幽默 文艺 哲学 人性")...)
	case "show":
		return append([]string{"全部"}, channelWords("真人秀 脱口秀 音乐 喜剧 搞笑 旅行 竞技 选秀 访谈 谈话 舞蹈 街舞 说唱 乐队 嘻哈 亲子 萌娃 恋爱 情感 职场 文化 生活 游戏 推理 悬疑 密室 生存 偶像 明星 时尚 运动 体育 篮球 足球 汽车 辩论 演讲 表演 演技 相声 文学 诗词 传统文化 纪实 历史 艺术 教育 歌舞 家庭 爱情 冒险 探险 自然 宠物 励志 治愈 成长 青春 校园 社会 女性 军事")...)
	case "doc":
		return append([]string{"全部"}, channelWords("自然 人文 社会 历史 美食 饮食 地理 科学 宇宙 天文 太空 动物 植物 海洋 生态 环保 艺术 音乐 摇滚 舞蹈 传记 人物 运动 体育 足球 军事 战争 二战 考古 文物 博物馆 建筑 设计 摄影 旅行 探险 犯罪 医疗 医学 健康 教育 经济 金融 商业 政治 科技 文化 文学 生活 纪实 真实 宗教 哲学 心理 城市 农村 女性 儿童 家庭 灾难 生物 人类 生命 时尚 新闻 传统 航空 物理 BBC NHK 国家地理 Netflix HBO PBS Discovery CCTV 央视")...)
	default:
		return append([]string{"全部"}, channelWords("剧情 爱情 喜剧 悬疑 古装 都市 家庭 犯罪 刑侦 奇幻 科幻 武侠 仙侠 玄幻 历史 战争 年代 青春 校园 职场 动作 谍战 军旅 抗战 医疗 律政 商战 农村 宫廷 宫斗 权谋 穿越 重生 甜宠 偶像 励志 探案 推理 惊悚 恐怖 冒险 警匪 黑帮 反腐 民国 革命 神话 女性 婚姻 亲情 友情 成长 治愈 现实 社会 复仇 创业 运动 音乐 传记 灾难 丧尸 吸血鬼 超级英雄 政治 西部 情景喜剧 黑色幽默 迷你剧 小说改编")...)
	}
}

var channelCountryWords = channelWords("中国大陆 中国香港 中国台湾 日本 韩国 美国 英国 法国 德国 意大利 西班牙 印度 泰国 俄罗斯 加拿大 澳大利亚 爱尔兰 瑞典 丹麦 挪威 芬兰 荷兰 比利时 瑞士 奥地利 波兰 捷克 匈牙利 葡萄牙 希腊 冰岛 土耳其 以色列 伊朗 新西兰 新加坡 马来西亚 越南 菲律宾 印度尼西亚 巴西 墨西哥 阿根廷 南非")

func channelRegions(mode string) []string {
	base := append([]string{"全部", "华语", "欧美"}, channelCountryWords...)
	if mode != "show" {
		return base
	}
	out := make([]string, 0, len(base)-3)
	for _, region := range base {
		if region == "冰岛" || region == "伊朗" || region == "越南" || region == "印度尼西亚" {
			continue
		}
		out = append(out, region)
	}
	return out
}

func channelYears() []string {
	year := time.Now().Year()
	years := []string{"全部"}
	for y := year; y >= 2010; y-- {
		years = append(years, strconv.Itoa(y))
	}
	return append(years, "2000年代", "90年代", "80年代", "70年代", "60年代", "更早")
}

func channelFilterRow(label string, options []string, selected *ui.Signal[string]) {
	expanded := ui.NewSignal(false)
	ui.Dynamic(func() {
		open := expanded.Get()
		current := ""
		if !open && len(options) > 12 {
			current = selected.Get()
		}
		ui.Column().Style(s.Width(s.Fill), s.Gap(4)).Children(func() {
			ui.Row().Style(rowStyle, s.Justify(s.SpaceBetween)).Children(func() {
				ui.Text(label).Style(mutedStyle, s.FontSize(12))
				if len(options) > 12 {
					ui.Button(func() string {
						if expanded.Get() {
							return "收起"
						}
						return "展开"
					}).Style(s.MinHeight(28), s.Padding(0, 8), s.Radius(14)).OnClick(func() { expanded.Set(!expanded.Peek()) })
				}
			})
			renderOption := func(option string) {
				active := func() bool { return selected.Get() == option }
				ui.ButtonBase().Label(label+" "+option).AccessSelected(active).
					Style(s.Shrink(0), s.Height(32), s.Radius(16), s.Padding(0, 12), s.Dynamic(func() s.Attr {
						if active() {
							return s.Background(s.Palette.Accent)
						}
						return s.Background(s.Palette.Surface)
					})).OnClick(func() { selected.Set(option) }).Children(func() {
					ui.Text(option).Style(s.FontSize(12), s.SingleLine(true), s.TextColor(func() s.Color {
						if active() {
							return videoInk
						}
						return s.Palette.Text
					}))
				})
			}
			if open {
				ui.Row().Style(rowStyle, s.Wrap(true), s.Gap(6)).Children(func() {
					for _, option := range options {
						renderOption(option)
					}
				})
				return
			}
			visible := options[:min(12, len(options))]
			if current != "" && !slices.Contains(visible, current) {
				visible = append(append([]string{}, visible...), current)
			}
			ui.Row().Style(rowStyle, s.Overflow(s.ScrollX), s.Gap(6)).Children(func() {
				for _, option := range visible {
					renderOption(option)
				}
			})
		})
	})
}

func channelHeader(title string, sort *ui.Signal[string]) {
	ui.Row().Style(rowStyle, s.Justify(s.SpaceBetween)).Children(func() {
		ui.Text(title).Role(ui.RoleHeading).Level(1).Style(titleStyle, s.FontSize(24), s.SingleLine(true))
		ui.Row().Style(s.Gap(6)).Children(func() {
			for _, item := range []struct{ label, value string }{{"最热", "U"}, {"最新", "R"}, {"高分", "S"}} {
				active := func() bool { return sort.Get() == item.value }
				ui.ButtonBase().Label(item.label).AccessSelected(active).Style(s.Height(32), s.Radius(16), s.Padding(0, 12), s.Dynamic(func() s.Attr {
					if active() {
						return s.Background(s.Palette.Accent)
					}
					return s.Background(s.Palette.Surface)
				})).OnClick(func() { sort.Set(item.value) }).Children(func() {
					ui.Text(item.label).Style(s.FontSize(13), s.TextColor(func() s.Color {
						if active() {
							return videoInk
						}
						return s.Palette.Text
					}))
				})
			}
		})
	})
}

func channelRequest(mode, genre, region, year, sort string, start int) []url.Values {
	common := func() url.Values {
		q := url.Values{"limit": {"25"}, "start": {strconv.Itoa(start)}, "sort": {sort}}
		if region != "" && region != "全部" {
			q.Set("region", region)
		}
		if year != "" && year != "全部" {
			q.Set("year", year)
		}
		return q
	}
	genreValue := genre
	if genreValue == "全部" {
		genreValue = ""
	}
	switch mode {
	case "movie":
		q := common()
		q.Set("kind", "movie")
		if genreValue != "" {
			q.Set("category", genreValue)
		}
		return []url.Values{q}
	case "show":
		q := common()
		q.Set("kind", "tv")
		q.Set("format", "综艺")
		if genreValue != "" {
			q.Set("category", genreValue)
		}
		return []url.Values{q}
	case "anime":
		var out []url.Values
		for _, item := range []struct{ kind, format string }{{"tv", "电视剧"}, {"movie", ""}} {
			q := common()
			q.Set("kind", item.kind)
			q.Set("category", "动画")
			if item.format != "" {
				q.Set("format", item.format)
			}
			if genreValue != "" {
				q.Set("label", genreValue)
			}
			out = append(out, q)
		}
		return out
	case "doc":
		var out []url.Values
		for _, item := range []struct{ kind, format string }{{"tv", "电视剧"}, {"movie", ""}} {
			q := common()
			q.Set("kind", item.kind)
			q.Set("category", "纪录片")
			if item.format != "" {
				q.Set("format", item.format)
			}
			if genreValue != "" {
				q.Set("label", genreValue)
			}
			out = append(out, q)
		}
		return out
	default:
		q := common()
		q.Set("kind", "tv")
		q.Set("format", "电视剧")
		if genreValue != "" {
			q.Set("category", genreValue)
		}
		return []url.Values{q}
	}
}

type channelCacheEntry struct {
	items []recommendation
	saved time.Time
}

// Cache only public first pages per site session. Pagination always fetches fresh data.
func (c *apiClient) channelList(ctx context.Context, query url.Values) ([]recommendation, error) {
	key := query.Encode()
	first := query.Get("start") == "0"
	var cached channelCacheEntry
	if first {
		c.mu.RLock()
		cached = c.channelPages[key]
		c.mu.RUnlock()
		if time.Since(cached.saved) < 5*time.Minute {
			return cached.items, nil
		}
	}
	items, err := c.doubanList(ctx, query, false)
	if err != nil {
		if ctx.Err() == nil && time.Since(cached.saved) < time.Hour {
			return cached.items, nil
		}
		return nil, err
	}
	if first && len(items) > 0 && ctx.Err() == nil {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.channelPages == nil {
			c.channelPages = make(map[string]channelCacheEntry)
		}
		if _, exists := c.channelPages[key]; !exists && len(c.channelPages) >= 24 {
			var oldest string
			for k, v := range c.channelPages {
				if oldest == "" || v.saved.Before(c.channelPages[oldest].saved) {
					oldest = k
				}
			}
			delete(c.channelPages, oldest)
		}
		c.channelPages[key] = channelCacheEntry{items, time.Now()}
	}
	return items, nil
}

// Retain successful sources until this page has been committed to the feed.
type channelBatch struct {
	lists  [][]recommendation
	loaded []bool
}

func (b *channelBatch) fetch(ctx context.Context, c *apiClient, requests []url.Values, preview func([]recommendation)) ([]recommendation, bool, error) {
	if b.lists == nil {
		b.lists = make([][]recommendation, len(requests))
		b.loaded = make([]bool, len(requests))
	}
	type result struct {
		i     int
		items []recommendation
		err   error
	}
	results := make(chan result, len(requests))
	pending := 0
	for i, q := range requests {
		if b.loaded[i] {
			continue
		}
		pending++
		go func() {
			items, err := c.channelList(ctx, q)
			results <- result{i, items, err}
		}()
	}
	var lastErr error
	for ; pending > 0; pending-- {
		select {
		case <-ctx.Done():
			return mergeChannelLists(b.lists, ctx.Err())
		case r := <-results:
			if r.err != nil {
				lastErr = r.err
				continue
			}
			b.loaded[r.i] = true
			b.lists[r.i] = r.items
			if pending > 1 && preview != nil && len(r.items) > 0 {
				partial, _, _ := mergeChannelLists(b.lists, nil)
				preview(partial)
			}
		}
	}
	return mergeChannelLists(b.lists, lastErr)
}

func mergeChannelLists(lists [][]recommendation, err error) ([]recommendation, bool, error) {
	maxLen := 0
	for _, list := range lists {
		maxLen = max(maxLen, len(list))
	}
	seen := map[string]bool{}
	var merged []recommendation
	for index := 0; index < maxLen; index++ {
		for _, list := range lists {
			if index >= len(list) {
				continue
			}
			item := list[index]
			key := item.ID
			if key == "" {
				key = item.Title + "|" + item.Year
			}
			if !seen[key] {
				seen[key] = true
				merged = append(merged, item)
			}
		}
	}
	return merged, maxLen >= 25, err
}

func (a *app) channelFeed(scroll *ui.ScrollState, mode, genre, region, year, sort string) {
	var batch channelBatch
	progressiveFeed(a, scroll, func(ctx context.Context, client *apiClient, page int, preview func([]recommendation)) ([]recommendation, bool, error) {
		items, more, err := batch.fetch(ctx, client, channelRequest(mode, genre, region, year, sort, (page-1)*25), preview)
		if err == nil {
			batch = channelBatch{}
		}
		return items, more, err
	}, a.recommendationCard)
}

func (a *app) phoneCatalog(category browseCategory, scroll *ui.ScrollState) {
	mode := category.kind
	sort := ui.NewSignal("U")
	genre := ui.NewSignal("全部")
	region := ui.NewSignal("全部")
	year := ui.NewSignal("全部")
	channelHeader(category.label, sort)
	channelFilterRow("类型", channelGenres(mode), genre)
	channelFilterRow("地区", channelRegions(mode), region)
	channelFilterRow("年代", channelYears(), year)
	ui.Dynamic(func() {
		a.channelFeed(scroll, mode, genre.Get(), region.Get(), year.Get(), sort.Get())
	})
}

var weekLabels = []string{"周一", "周二", "周三", "周四", "周五", "周六", "周日"}

type showTimeItem struct {
	Name, Rating string
	NameCN       string `json:"name_cn"`
	AirDate      string `json:"air_date"`
	Weekday      int
	Images       struct{ Large, Common, Medium, Small, Grid string }
}
type showTimeSlot struct {
	Time  string
	Items []showTimeItem
}
type showTimeDay struct {
	EN, CN  string
	Slots   []showTimeSlot
	Unknown []showTimeItem
}
type showTimes struct {
	Days    []showTimeDay
	Unknown []showTimeItem
}

func (data showTimes) day(i int) showTimeDay {
	weekday := time.Weekday((i + 1) % 7).String()[:3]
	for j, d := range data.Days {
		if d.EN != weekday && !(d.EN == "" && j == i) {
			continue
		}
		if d.Unknown == nil {
			for _, item := range data.Unknown {
				if item.Weekday == i {
					d.Unknown = append(d.Unknown, item)
				}
			}
		}
		d.CN = firstNonempty(d.CN, weekLabels[i])
		return d
	}
	return showTimeDay{CN: weekLabels[i]}
}
func (a *app) broadcast(schedule bool, day *ui.Signal[string]) {
	reload := ui.NewSignal(0)
	ui.Dynamic(func() {
		reload.Get()
		var times showTimes
		var days []bangumiDay
		status := ui.NewSignal("加载中…")
		a.load(func(ctx context.Context, c *apiClient) func() {
			var err error
			if schedule {
				times, err = requestJSON[showTimes](ctx, c, "/api/bangumi/schedule")
			} else {
				days, err = requestJSON[[]bangumiDay](ctx, c, "/api/bangumi/calendar")
			}
			return func() {
				if err != nil {
					status.Set("放送信息加载失败")
					return
				}
				status.Set("")
			}
		})
		ui.Dynamic(func() {
			if status.Get() != "" {
				ui.Text(status.Get()).Style(mutedStyle)
				if status.Get() != "加载中…" {
					ui.Button("重新加载").OnClick(func() { reload.Set(reload.Peek() + 1) })
				}
				return
			}
			for i, label := range weekLabels {
				if label != day.Get() {
					continue
				}
				if schedule {
					a.timeLine(times.day(i))
					return
				}
				entries := bangumiRecommendations(days, time.Weekday((i+1)%7))
				if len(entries) == 0 {
					ui.Text(label + "暂无放送安排").Style(mutedStyle)
				}
				mobileGrid(entries, 12, a.recommendationCard)
			}
		})
	})
}

func (a *app) timeLine(d showTimeDay) {
	n := len(d.Unknown)
	for _, slot := range d.Slots {
		n += len(slot.Items)
	}
	if n == 0 {
		ui.Text(d.CN + "暂无放送安排").Style(mutedStyle)
		return
	}
	ui.Textf("%s  %s · 共 %d 部", d.CN, d.EN, n).Style(s.FontWeight(s.Bold))
	card := func(item showTimeItem) {
		im := item.Images
		year, _, _ := strings.Cut(item.AirDate, "-")
		a.recommendationCard(recommendation{Title: firstNonempty(item.NameCN, item.Name), Year: year, Rate: item.Rating, Poster: firstNonempty(im.Large, im.Common, im.Medium, im.Small, im.Grid)})
	}
	if len(d.Slots) == 0 {
		ui.Text("暂无固定放送时刻").Style(mutedStyle)
	}
	for _, slot := range d.Slots {
		ui.Row().Style(rowStyle, s.Gap(0), s.Align(s.Start)).Children(func() {
			ui.Text(slot.Time).Style(s.Width(72), s.Padding(6, 12, 0, 0), s.FontSize(14), s.TextAlign(s.End), mutedStyle)
			ui.Box().Style(s.Width(24), s.AlignSelf(s.Stretch), s.Align(s.Center), s.Padding(8, 0)).Children(func() {
				ui.Box().Style(s.Position(s.Absolute), s.Left(12), s.Top(0), s.Bottom(0), s.Width(1), s.Background(s.Palette.Border))
				ui.Box().Style(s.Width(10), s.Height(10), s.Radius(5), s.Background(s.Palette.Accent))
			})
			ui.Column().Style(equalCellStyle).Children(func() { homeShelf(slot.Time, 128, slot.Items, card) })
		})
	}
	if len(d.Unknown) > 0 {
		ui.Textf("未知时间 · 共 %d 部", len(d.Unknown)).Style(s.FontWeight(s.Bold))
		ui.Row().Style(rowStyle, s.Wrap(true), s.Gap(12)).Children(func() {
			for _, item := range d.Unknown {
				ui.Column().Style(s.Width(128)).Children(func() { card(item) })
			}
		})
	}
}
