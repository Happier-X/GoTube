package main

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type boxQuery struct {
	key, category string
	page          int
	filters       map[string]string
}
type boxShelf struct {
	position   boxQuery
	parents    []boxQuery
	folders    []tvbox.Category
	remote     map[string]bool
	wall       map[int]bool
	sites      []cmsSite
	categories []tvbox.Category
	items      []searchResult
	pages      int
	identity   string
}

func (c *apiClient) remoteShelf(ctx context.Context, q boxQuery, old *boxShelf) (*boxShelf, error) {
	if !c.inPlaybackScope(q.key, false) || q.page < 1 || q.page > 10000 {
		return nil, errCMS
	}
	out := &boxShelf{sites: old.sites, remote: old.remote, identity: "server/" + q.key}
	if q.category == "" {
		reply, err := requestJSON[struct{ Categories []catalogOption }](ctx, c, sourceSearchEndpoint+"/categories?source="+url.QueryEscape(q.key))
		if err != nil {
			return nil, err
		}
		for _, cat := range reply.Categories {
			if cat.ID != "" && cat.Name != "" && len(out.categories) < 100 {
				out.categories = append(out.categories, tvbox.Category{ID: cat.ID, Name: cat.Name})
			}
		}
		if len(out.categories) == 0 {
			return nil, errCMS
		}
		return out, nil
	}
	if old.identity != out.identity || !slices.ContainsFunc(old.categories, func(cat tvbox.Category) bool { return cat.ID == q.category }) {
		return nil, errCMS
	}
	reply, err := requestJSON[catalogVideoPage](ctx, c, catalogVideoPath(sourceSearchEndpoint, q.key, q.category, q.page, false))
	if err != nil {
		return nil, err
	}
	out.categories, out.pages = old.categories, reply.PageCount
	for _, item := range reply.Results {
		if item.ID != "" && item.Title != "" && item.Source == q.key && len(out.items) < 100 {
			out.items = append(out.items, item)
		}
	}
	return out, nil
}

func (c *apiClient) boxShelf(ctx context.Context, q boxQuery, old *boxShelf) (*boxShelf, error) {
	if old != nil && old.remote[q.key] {
		return c.remoteShelf(ctx, q, old)
	}
	var p *cmsPlan
	if c.directEnabled() {
		p = c.directPlan(ctx)
	}
	shelf := &boxShelf{wall: map[int]bool{}}
	if p != nil {
		shelf.sites = slices.Clone(p.Sources)
	}
	if q.key == "" {
		shelf.remote = map[string]bool{}
		if p == nil || p.Server {
			reply, err := requestJSON[struct{ Sources []catalogOption }](ctx, c, sourceSearchEndpoint+"/sources")
			if err != nil && len(shelf.sites) == 0 {
				return nil, err
			}
			for _, s := range reply.Sources {
				if !c.inPlaybackScope(s.Key, false) || shelf.remote[s.Key] || (p != nil && p.site(s.Key) != nil) {
					continue
				}
				shelf.remote[s.Key] = true
				shelf.sites = append(shelf.sites, cmsSite{Key: s.Key, Name: s.Name})
			}
		}
		return shelf, nil
	}
	if p == nil {
		return nil, errCMS
	}
	site := p.site(q.key)
	if site == nil || !c.inPlaybackScope(q.key, false) || q.page < 1 || q.page > 10000 {
		return nil, errCMS
	}
	shelf.identity = site.Key + "/" + site.cacheIdentity()
	shelf.position = q
	if q.category != "" {
		if old == nil || old.identity != shelf.identity {
			return nil, errCMS
		}
		same := func(cat tvbox.Category) bool { return cat.ID == q.category }
		switch {
		case q.category == old.position.category:
			shelf.parents = old.parents
		case len(old.parents) > 0 && old.parents[len(old.parents)-1].category == q.category:
			shelf.parents = old.parents[:len(old.parents)-1]
		case slices.ContainsFunc(old.categories, same):
		case len(old.parents) < 20 && slices.ContainsFunc(old.folders, same):
			shelf.parents = append(slices.Clone(old.parents), old.position)
		default:
			return nil, errCMS
		}
		shelf.categories = old.categories
	}
	data, err := c.direct.shelfData(ctx, p, *site, q)
	if err != nil {
		return nil, err
	}
	cats, rows, count, err := tvbox.DecodeBrowse(data)
	if err != nil {
		return nil, err
	}
	blocked := func(value string) bool {
		return slices.ContainsFunc(p.Blocked, func(word string) bool { return word != "" && strings.Contains(value, word) })
	}
	if q.category == "" {
		for _, cat := range cats {
			if cat.ID != "" && len(cat.ID) <= 256 && cat.Name != "" && !blocked(cat.Name) && len(shelf.categories) < 100 {
				shelf.categories = append(shelf.categories, cat)
			}
		}
		if len(rows) == 0 && site.Plugin != nil {
			if raw, e := c.direct.invokeSpider(ctx, p, *site, "homeVod", "", ""); e == nil {
				_, rows, _, _ = tvbox.DecodeBrowse([]byte(raw))
			}
		}
	} else {
		shelf.pages = count
	}
	for _, row := range rows {
		v := row.Vod
		if v.Action != "" || len(v.ID) > 2048 || v.Title == "" || blocked(v.TypeName) || blocked(v.Class) {
			continue
		}
		if v.Folder {
			if v.ID != "" && v.ID != q.category && len(shelf.folders) < 100 && !blocked(v.Title) {
				shelf.folders = append(shelf.folders, tvbox.Category{ID: v.ID, Name: v.Title})
			}
			continue
		}
		video := managedVideos([]tvbox.VodDetail{row})[0]
		if v.SearchOnly() {
			shelf.wall[len(shelf.items)] = true
		}
		item := video.result(*site)
		shelf.items = append(shelf.items, item)
		if len(shelf.items) == 100 {
			break
		}
	}
	c.direct.mu.Lock()
	current := c.direct.plan == p
	c.direct.mu.Unlock()
	if !current || ctx.Err() != nil || !c.directEnabled() {
		return nil, errCMS
	}
	return shelf, nil
}

func (d *directCatalog) shelfData(ctx context.Context, p *cmsPlan, site cmsSite, q boxQuery) ([]byte, error) {
	if site.Plugin != nil {
		op, flag := "home", ""
		if q.category != "" {
			op = "category"
			filters := q.filters
			if filters == nil {
				filters = map[string]string{}
			}
			raw, err := json.Marshal(filters)
			if err != nil {
				return nil, err
			}
			flag = strconv.Itoa(q.page) + "\n" + string(raw)
		}
		result, err := d.invokeSpider(ctx, p, site, op, q.category, flag)
		return []byte(result), err
	}
	if !cmsEndpoint.MatchString(site.API) {
		return nil, errCMS
	}
	params := url.Values{"ac": {"list"}}
	if q.category != "" {
		action := "detail"
		if strings.HasPrefix(site.Key, "tb_xml_") {
			action = "videolist"
		}
		params.Set("ac", action)
		params.Set("t", q.category)
		params.Set("pg", strconv.Itoa(q.page))
		for _, key := range []string{"area", "year", "lang", "class", "by", "sort", "letter", "state", "version"} {
			if v := q.filters[key]; v != "" {
				params.Set(key, v)
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, "GET", site.API+"?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "okhttp/4.12.0")
	resp, err := d.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, errCMS
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (2<<20)+1))
	if err != nil || len(data) > 2<<20 {
		return nil, errCMS
	}
	return data, nil
}

func (a *app) boxBrowse() {
	t := a.task()
	shelf := ui.NewSignal[*boxShelf](nil)
	current := boxQuery{}
	load := func(q boxQuery) {
		if t.busy.Peek() {
			return
		}
		previous := shelf.Peek()
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 20*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			next, err := c.boxShelf(ctx, q, previous)
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set("未能读取片源，请检查授权或换一个片源")
					return
				}
				current = q
				shelf.Set(next)
			}
		})
	}
	load(boxQuery{})
	content := func() {
		if a.api.direct != nil && a.api.direct.engineManager != nil {
			a.engineControls(a.api.direct.engineManager)
		} else if a.api.direct != nil && a.api.direct.engine != nil {
			ui.Text("本机 T3 引擎已配置，仅加载本机授权的 JAR").Style(mutedStyle)
		}
		ui.Button("网盘登录与分享播放").Style(touchStyle).OnClick(func() { a.router.Push("/drive-companion") })
		ui.Button("OpenList / WebDAV 媒体库").Style(touchStyle).OnClick(func() { a.router.Push("/tvbox-library") })
		ui.Button("重新加载片源").Style(touchStyle).Disabled(t.busy).OnClick(func() { load(boxQuery{}) })
		t.feedback()
		ui.Dynamic(func() {
			page := shelf.Get()
			if page == nil {
				return
			}
			q := current
			if len(page.sites) == 0 {
				ui.Text("暂无已授权且支持分类的片源").Style(mutedStyle)
				return
			}
			choice := func(label string, active bool, next boxQuery) {
				b := ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() { load(next) })
				if active {
					b.Style(s.TextColor(s.Palette.Accent))
				}
			}
			strip := func(label string, content func()) {
				ui.Text(label).Style(mutedStyle)
				ui.Row().Style(s.Width(s.Fill), s.Gap(6), s.Overflow(s.ScrollX)).Children(content)
			}
			if q.key == "" {
				ui.Text("选择片源查看推荐和分类").Style(mutedStyle)
				for _, site := range page.sites {
					choice(firstNonempty(site.Name, site.Key), false, boxQuery{key: site.Key, page: 1})
				}
				return
			}
			for _, site := range page.sites {
				if site.Key == q.key {
					ui.Text(firstNonempty(site.Name, site.Key)).Style(titleStyle)
				}
			}
			strip("分类", func() {
				choice("推荐", q.category == "", boxQuery{key: q.key, page: 1})
				for _, cat := range page.categories {
					choice(cat.Name, q.category == cat.ID, boxQuery{key: q.key, category: cat.ID, page: 1})
				}
			})
			for _, cat := range page.categories {
				if cat.ID != q.category {
					continue
				}
				for _, filter := range cat.Filters[:min(10, len(cat.Filters))] {
					strip(firstNonempty(filter.Name, filter.Key), func() {
						for _, option := range filter.Options[:min(50, len(filter.Options))] {
							next := q
							next.page = 1
							next.filters = maps.Clone(q.filters)
							if next.filters == nil {
								next.filters = map[string]string{}
							}
							next.filters[filter.Key] = option.Value
							choice(option.Name, q.filters[filter.Key] == option.Value, next)
						}
					})
				}
			}
			if len(page.parents) > 0 {
				choice("返回上级目录", false, page.parents[len(page.parents)-1])
			}
			for _, folder := range page.folders {
				choice("目录 · "+folder.Name, false, boxQuery{key: q.key, category: folder.ID, page: 1})
			}
			if len(page.items) == 0 && len(page.folders) == 0 {
				ui.Text("本页暂无影片，可以选择其他分类或换源").Style(mutedStyle)
			}
			if q.category != "" {
				ui.Row().Style(rowStyle).Children(func() {
					if q.page > 1 {
						prev := q
						prev.page--
						choice("上一页", false, prev)
					}
					ui.Text("第 " + strconv.Itoa(q.page) + " 页")
					if q.page < page.pages || (page.pages == 0 && len(page.items) > 0) {
						next := q
						next.page++
						choice("下一页", false, next)
					}
				})
			}
			for i, item := range page.items {
				a.mediaRow(item.Title, strings.TrimSpace(item.Year+" "+item.Remarks), item.Poster, func() {
					if page.wall[i] {
						a.searchFromHome(item.Title)
						return
					}
					a.openDetail(item.Source, item.ID)
				})
			}
		})
	}
	if runtime.GOOS != "android" {
		content()
		return
	}
	ui.ScrollView().Style(scrollBodyStyle).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(8), s.Padding(12)).Children(content)
	})
}
