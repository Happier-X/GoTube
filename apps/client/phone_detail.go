package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/egoist/mygo/ui/netimage"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

type doubanPerson struct {
	Name, Photo, Role string
}

// Optional artwork varies between providers. A missing picture should
// never discard a valid subject and its episode information.
func (p *doubanPerson) UnmarshalJSON(raw []byte) error {
	var v struct {
		Name               string
		Avatar, Pic, Roles json.RawMessage
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	p.Name = v.Name
	var roles []string
	if json.Unmarshal(v.Roles, &roles) == nil {
		p.Role = strings.Join(roles, " / ")
	}
	for _, image := range []json.RawMessage{v.Avatar, v.Pic} {
		var direct string
		var sizes struct{ Normal, Small, Large string }
		if json.Unmarshal(image, &direct) != nil {
			_ = json.Unmarshal(image, &sizes)
		}
		if u := firstNonempty(direct, sizes.Normal, sizes.Small, sizes.Large); isAllowedPlaybackURL(u) {
			p.Photo = u
			break
		}
	}
	return nil
}

type doubanInfo struct {
	Title        string                         `json:"title"`
	Year         string                         `json:"year"`
	CoverURL     string                         `json:"cover_url"`
	Pic          struct{ Large, Normal string } `json:"pic"`
	Original     string                         `json:"original_title"`
	EpisodeCount int                            `json:"episodes_count"`
	EpisodeInfo  string                         `json:"episodes_info"`
	Rating       *struct {
		Value float64
		Count int
	}
	Subtitle                                              string `json:"card_subtitle"`
	Aka, Pubdate, Genres, Countries, Languages, Durations []string
	Directors, Actors                                     []doubanPerson
	Intro                                                 string
}

func (v doubanInfo) lines() []string {
	var lines []string
	if v.Rating != nil && v.Rating.Count > 0 {
		lines = append(lines, fmt.Sprintf("豆瓣 %.1f · %d 人评价", v.Rating.Value, v.Rating.Count))
	}
	if v.Subtitle != "" {
		lines = append(lines, v.Subtitle)
	}
	add := func(label string, values []string) {
		if len(values) > 0 {
			lines = append(lines, label+" · "+strings.Join(values, " / "))
		}
	}
	if v.Original != "" {
		add("原名", []string{v.Original})
	}
	if v.EpisodeCount > 0 {
		lines = append(lines, fmt.Sprintf("共 %d 集", v.EpisodeCount))
	}
	if v.EpisodeInfo != "" {
		lines = append(lines, v.EpisodeInfo)
	}
	add("别名", v.Aka)
	add("上映", v.Pubdate)
	add("类型", v.Genres)
	add("地区", v.Countries)
	add("语言", v.Languages)
	add("片长", v.Durations)
	names := func(people []doubanPerson) []string {
		var result []string
		for _, person := range people {
			if person.Name != "" {
				result = append(result, person.Name)
			}
		}
		return result
	}
	add("导演", names(v.Directors))
	add("演员", names(v.Actors))
	if v.Intro != "" {
		lines = append(lines, plainDescription(v.Intro))
	}
	return lines
}

type doubanComment struct {
	UserName, UserAvatar, Time, Content string
	Rating, Votes                       int
}
type commentPage struct {
	Comments []doubanComment
	HasMore  bool
	Total    int
}

func commentPath(id string, start int) string {
	return fmt.Sprintf("/api/douban-comments?id=%s&start=%d&limit=20", url.QueryEscape(id), start)
}

func (p *commentPage) appendPage(page commentPage) {
	p.Comments = append(p.Comments, page.Comments...)
	p.Total = max(page.Total, len(p.Comments))
	p.HasMore = page.HasMore && len(page.Comments) > 0
}

func renderComment(v doubanComment) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(6), s.Padding(8, 0)).Children(func() {
		ui.Row().Style(rowStyle).Children(func() {
			if strings.HasPrefix(v.UserAvatar, "https://") && isAllowedPlaybackURL(v.UserAvatar) {
				netimage.Image(v.UserAvatar, netimage.Options{MaxSide: 96}).Style(s.Width(32), s.Height(32), s.Radius(16), s.Shrink(0))
			}
			ui.Column().Style(equalCellStyle, s.Gap(2)).Children(func() {
				ui.Text(v.UserName).Style(s.Width(s.Fill), s.SingleLine(true), s.FontWeight(s.Bold))
				ui.Text(v.Time).Style(mutedStyle, s.SingleLine(true))
			})
			if v.Votes > 0 {
				ui.Textf("%d 有用", v.Votes).Style(mutedStyle)
			}
		})
		if v.Rating > 0 {
			n := min(5, v.Rating)
			ui.Text(strings.Repeat("★", n) + strings.Repeat("☆", 5-n)).Style(s.TextColor(s.Hex("#f99b01")))
		}
		ui.Text(plainDescription(v.Content)).Style(s.Width(s.Fill))
	})
}

func (a *app) doubanComments(id string) {
	task := a.task()
	var page commentPage
	revision := ui.NewSignal(0)
	more := func() {
		if task.busy.Peek() || !a.mobileConfig.Peek().EnableComments {
			return
		}
		path := commentPath(id, len(page.Comments))
		task.busy.Set(true)
		task.status.Set("")
		ctx, cancel := context.WithTimeout(task.ctx, 20*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			next, err := requestJSON[commentPage](ctx, c, path)
			return func() {
				if task.ctx.Err() != nil || !a.mobileConfig.Peek().EnableComments {
					return
				}
				task.busy.Set(false)
				if err != nil {
					task.status.Set(humanError(err))
					return
				}
				page.appendPage(next)
				revision.Set(revision.Peek() + 1)
			}
		})
	}
	ui.Dynamic(func() {
		revision.Get()
		n := len(page.Comments)
		if n > 0 {
			if page.Total > n {
				ui.Textf("共 %d 条短评", page.Total).Style(mutedStyle)
			} else {
				ui.Textf("已加载 %d 条短评", n).Style(mutedStyle)
			}
			for _, v := range page.Comments {
				renderComment(v)
			}
		} else if revision.Peek() > 0 {
			ui.Text("暂无短评").Style(mutedStyle)
		}
		if page.HasMore || revision.Peek() == 0 {
			ui.Button(func() string {
				if task.busy.Get() {
					return "正在加载…"
				}
				if task.status.Get() != "" {
					return "重试"
				}
				return "加载更多短评"
			}).Disabled(task.busy).Style(touchStyle).OnClick(more)
		}
	})
	ui.Text(task.status).Style(dangerStyle)
	more()
}

func (a *app) doubanInfo(id string, info *ui.Signal[*doubanInfo]) {
	ui.Column().Style(s.Width(s.Fill), s.Gap(8)).Children(func() {
		ui.Dynamic(func() {
			var data *doubanInfo
			if info != nil {
				data = info.Get()
			}
			a.optionalDetail("豆瓣资料", func(ctx context.Context, c *apiClient) ([]string, error) {
				if data != nil {
					return data.lines(), nil
				}
				v, err := c.subjectInfo(ctx, id)
				return v.lines(), err
			}, nil)
		})
		ui.Show(func() bool { return a.mobileConfig.Get().EnableComments }, func() {
			ui.Text("豆瓣评论").Role(ui.RoleHeading).Level(3).Style(titleStyle)
			a.doubanComments(id)
		})
	})
}

// Keep title matching separate from episode labels. "季度" and "部分"
// describe a quarter or a section, not a season.
var phoneSeasonPattern = regexp.MustCompile(`(?i)第[\s　]*(\d+|` + chineseOrdinal + `)[\s　]*(?:季(?:$|[^度节節])|部(?:$|[^分]))|\b(?:season[\s　]*|s)(\d+)\b`)

func phoneSeason(title string) int {
	match := phoneSeasonPattern.FindStringSubmatch(episodeNotation(title))
	for i := 1; i < len(match); i++ {
		if n, err := strconv.Atoi(episodeOrdinal(match[i])); err == nil && n > 0 {
			return n
		}
	}
	return 1
}

func providerSeason(d *searchResult) int {
	season := phoneSeason(d.Title)
	first := 0
	for i := range d.Episodes {
		if m := seasonEpisode.FindStringSubmatch(numberedEpisode(rawEpisode(d, i))); m != nil {
			n := atoi(m[1])
			if n == season {
				return season
			}
			if first == 0 && n > 0 && n <= 9999 {
				first = n
			}
		}
	}
	if first > 0 {
		return first
	}
	return season
}

type phoneTMDB struct {
	Backdrop                                                        string
	TMDBID, MediaType, Title, Poster, Rating, ReleaseDate, Overview string
	Genres                                                          []struct{ Name string }
}

type phoneEpisode struct {
	Number int `json:"episode_number"`
	Name   string
	slot   int
}

type episodeRef struct{ season, number int }

func ambiguousEpisodeLabel(title string) bool {
	label := strings.ToUpper(episodeLabelNotation(title))
	return splitEpisodeDigits.MatchString(label) || episodePart.MatchString(titleKey(label))
}

// A metadata episode number is not a provider array index. Use the same
// mapping for names and taps. Duplicate labels cannot identify a slot.
func providerEpisodeSlots(d *searchResult) map[episodeRef]int {
	slots := make(map[episodeRef]int)
	explicit, seasonal := false, false
	for i := range d.Episodes {
		label := numberedEpisode(rawEpisode(d, i))
		if label == "" {
			continue
		}
		explicit = true
		var ref episodeRef
		if m := seasonEpisode.FindStringSubmatch(label); m != nil {
			if !seasonal {
				clear(slots)
				seasonal = true
			}
			ref.season = atoi(m[1])
			if ref.season < 1 {
				continue
			}
			ref.number = atoi(m[2])
		} else if m := episodeNumber.FindStringSubmatch(label); !seasonal && m != nil {
			ref.number = atoi(m[1])
		}
		if ref.number < 1 || ref.number > 99999 {
			continue
		}
		if _, duplicate := slots[ref]; duplicate {
			slots[ref] = -1
		} else {
			slots[ref] = i
		}
	}
	if !explicit {
		number := 0
		for i := range d.Episodes {
			title := rawEpisode(d, i)
			if bonusEpisode(title) {
				continue
			}
			// A split or combined file can cover a fraction of an episode
			// or several episodes. Later positions are no longer reliable.
			if ambiguousEpisodeLabel(title) {
				break
			}
			number++
			slots[episodeRef{number: number}] = i
		}
	}
	return slots
}

func seasonSlots(d *searchResult, season, start int) map[int]int {
	slots := make(map[int]int)
	for ref, slot := range providerEpisodeSlots(d) {
		if ref.season == 0 || ref.season == season {
			slots[ref.number] = slot
		}
	}
	if start > 0 && len(slots) > 0 {
		// Anchor a manual correction at the first episode in story order,
		// preserving gaps, provider ordering and season boundaries.
		first := 100000
		for n := range slots {
			first = min(first, n)
		}
		adjusted := make(map[int]int, len(slots))
		for n, slot := range slots {
			adjusted[start+(n-first)] = slot
		}
		return adjusted
	}
	return slots
}

func (c *apiClient) providerSeasonEpisodes(ctx context.Context, id, season, start int, d *searchResult) ([]phoneEpisode, error) {
	slots := seasonSlots(d, season, start)
	limit := 0
	for n, slot := range slots {
		if slot >= 0 {
			limit = max(limit, n)
		}
	}
	if limit == 0 {
		return nil, nil
	}
	eps, err := c.phoneSeasonEpisodes(ctx, id, season, limit)
	items := eps[:0]
	for _, ep := range eps {
		if slot, ok := slots[ep.Number]; ok && slot >= 0 {
			ep.slot = slot
			items = append(items, ep)
		}
	}
	return items, err
}

func (c *apiClient) phoneSeasonEpisodes(ctx context.Context, id, season, count int) ([]phoneEpisode, error) {
	out, err := requestJSON[struct{ Episodes []phoneEpisode }](ctx, c, fmt.Sprintf("/api/tmdb/episodes?id=%d&season=%d", id, season))
	if err != nil {
		return nil, err
	}
	names := map[int]string{}
	for _, ep := range out.Episodes {
		if ep.Number > 0 && ep.Number <= count && strings.TrimSpace(ep.Name) != "" {
			names[ep.Number] = strings.TrimSpace(ep.Name)
		}
	}
	var items []phoneEpisode
	for n := 1; n <= count; n++ {
		if name := names[n]; name != "" {
			items = append(items, phoneEpisode{Number: n, Name: name})
		}
	}
	return items, nil
}

func (a *app) tmdbSheet(d *searchResult, selectEpisode func(int)) {
	if d.Title == "" || d.short || d.live || d.Source == "directplay" {
		return
	}
	open := ui.NewSignal(false)
	ui.Button("TMDB 补充资料").Style(touchStyle).OnClick(func() { open.Set(true) })
	mobile.Sheet(open, mobile.SheetOptions{Label: "TMDB 补充资料", Detents: []float32{.84, .95}}, func() {
		reload := ui.NewSignal(0)
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(10)).Children(func() {
				ui.Text("TMDB · " + d.Title).Style(titleStyle)
				ui.Dynamic(func() {
					reload.Get()
					listPage(a, func(ctx context.Context, c *apiClient) ([]phoneTMDB, error) {
						info, err := requestJSON[phoneTMDB](ctx, c, "/api/tmdb-details?title="+url.QueryEscape(d.Title))
						if err != nil || info.TMDBID == "" {
							return nil, err
						}
						return []phoneTMDB{info}, nil
					}, func() { reload.Set(reload.Peek() + 1) }, func(items []phoneTMDB) {
						info := items[0]
						meta := compactPlaybackMeta(info.ReleaseDate, info.Rating)
						for _, g := range info.Genres {
							if g.Name != "" {
								meta = append(meta, g.Name)
							}
						}
						a.mediaRow(info.Title, strings.Join(meta, " · "), info.Poster, nil)
						if raw, ok := strings.CutPrefix(info.TMDBID, "movie:"); ok && info.MediaType == "movie" {
							if id, err := strconv.Atoi(raw); err == nil && id > 0 {
								duration := ui.NewSignal(0)
								a.load(func(ctx context.Context, c *apiClient) func() {
									meta, _ := requestJSON[struct{ Runtime int }](ctx, c, fmt.Sprintf("/api/tmdb/detail?id=%d&type=movie", id))
									return func() { duration.Set(meta.Runtime) }
								})
								ui.Show(func() bool { return duration.Get() > 0 }, func() { ui.Textf("%d 分钟", duration.Peek()).Style(mutedStyle) })
							}
						}
						if info.Overview != "" {
							ui.Text(plainDescription(info.Overview))
						}
						raw, tv := strings.CutPrefix(info.TMDBID, "tv:")
						id, err := strconv.Atoi(raw)
						if !tv || err != nil || id <= 0 || info.MediaType != "tv" || len(d.Episodes) == 0 || selectEpisode == nil {
							return
						}
						season := ui.NewSignal(providerSeason(d))
						input := ui.NewSignal(strconv.Itoa(season.Peek()))
						retry := ui.NewSignal(0)
						ui.Row().Style(rowStyle).Children(func() {
							ui.Text("季度")
							ui.TextInput(input).Label("季度").Style(equalCellStyle, s.MinHeight(44))
							ui.Button("查看分集").Style(touchStyle).Disabled(func() bool { return atoi(input.Get()) < 1 }).OnClick(func() { season.Set(atoi(input.Peek())) })
						})
						ui.Dynamic(func() {
							n := season.Get()
							retry.Get()
							ui.Textf("第 %d 季 · 按当前片源集号播放，请核对季度", n).Style(mutedStyle)
							listPage(a, func(ctx context.Context, c *apiClient) ([]phoneEpisode, error) {
								return c.providerSeasonEpisodes(ctx, id, n, 0, d)
							}, func() { retry.Set(retry.Peek() + 1) }, func(eps []phoneEpisode) {
								for _, ep := range eps {
									ui.Button(fmt.Sprintf("第 %d 集 · %s", ep.Number, ep.Name)).Style(touchStyle, s.Width(s.Fill)).OnClick(func() { open.Set(false); selectEpisode(ep.slot) })
								}
							})
						})
					})
				})
			})
		})
	})
}
