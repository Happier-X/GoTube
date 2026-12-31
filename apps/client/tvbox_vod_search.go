// Adapted from MyDouyin ce63a428cf4f mode_tvbox.go SearchFiltered and
// tvbox/client.go SearchSites (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const (
	vodSearchSites   = 24
	vodSearchWorkers = 6
	vodSearchBudget  = 15 * time.Second
)

// Site keys and video IDs are only unique inside their own subscription.
// Keep the exact selected depot, parser list and plugin binding with each hit.
type vodSource struct {
	sel  *vodSelection
	page vodPage
}

type vodHit struct {
	source vodSource
	item   searchResult
}

type vodFilm struct {
	hit          vodHit
	detail       *tvbox.VodDetail
	alternatives []vodHit
}

func vodIdentity(v tvbox.Vod) searchResult {
	id, err := strconv.ParseInt(v.DoubanID, 10, 64)
	if err != nil {
		id = 0
	}
	return searchResult{ID: v.ID, Title: v.Title, Year: v.Year, TypeName: v.TypeName, DoubanID: id}
}

func (p vodProfile) film(ctx context.Context, h vodHit) (*vodFilm, error) {
	q := &h.source.page
	reader, err := p.reader(ctx, q)
	if err != nil {
		return nil, err
	}
	d, err := reader.Detail(ctx, q.site, h.item.ID)
	if err != nil {
		return nil, vodRequestError(err, errors.New("无法读取影片详情，请更换片源"))
	}
	h.item = fillIdentity(vodIdentity(d.Vod), h.item)
	return &vodFilm{hit: h, detail: d}, nil
}

type vodSearchResult struct {
	groups                     []searchGroup
	sources                    map[string]vodSource
	completed, failed, skipped int
	partial                    bool
}

func (r *vodSearchResult) hits(g searchGroup) []vodHit {
	out := make([]vodHit, 0, len(g.items))
	for _, v := range g.items {
		out = append(out, vodHit{r.sources[v.Source], v})
	}
	return out
}

type vodSearchJob struct {
	sub           tvbox.Subscription
	depot, active string
	order         int
	source        vodSource
}
type vodSearchReply struct {
	job     vodSearchJob
	sites   []vodSearchJob
	items   []searchResult
	skipped int
	err     error
}

func (p vodProfile) searchJob(ctx context.Context, j vodSearchJob, word string) (out vodSearchReply) {
	out.job = j
	site := j.source.page.site
	timeout := 8 * time.Second
	if site.Timeout > 0 && site.Timeout < 15 {
		timeout = time.Duration(site.Timeout) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if j.source.sel == nil {
		cfg, err := p.load(ctx, j.sub, j.depot, "")
		if err != nil {
			out.err = err
			return
		}
		sel := &vodSelection{sub: j.sub, cfg: cfg}
		sites := slices.Clone(cfg.Sites)
		if i := slices.IndexFunc(sites, func(s tvbox.Site) bool { return s.Key == j.active }); i > 0 {
			first := sites[i]
			copy(sites[1:i+1], sites[:i])
			sites[0] = first
		}
		for _, s := range sites {
			if !s.CanSearch() {
				continue
			}
			if len(out.sites) >= vodSearchSites {
				out.skipped++
				continue
			}
			out.sites = append(out.sites, vodSearchJob{order: j.order + len(out.sites), source: vodSource{sel, vodPage{site: s}}})
		}
		return
	}
	reader, err := p.reader(ctx, &out.job.source.page)
	if err != nil {
		out.err = err
		return
	}
	result, err := reader.Search(ctx, site, word, 1)
	if err != nil {
		out.err = err
		return
	}
	seen := map[string]bool{}
	for _, v := range result.Items {
		if v.SearchOnly() || v.Action != "" || v.Folder || strings.TrimSpace(v.Title) == "" || len(v.Title) > 1024 || len(v.ID) > 8192 || seen[v.ID] {
			continue
		}
		seen[v.ID] = true
		item := vodIdentity(v)
		item.Source = strconv.Itoa(j.order)
		item.SourceName = firstNonempty(j.source.sel.sub.Name, "未命名订阅") + " · " + site.Name
		out.items = append(out.items, item)
		if len(out.items) == 100 {
			break
		}
	}
	return
}

// Schedule loaders and searches in one pool. Only this goroutine owns the
// result set. Late replies cannot mutate it after the deadline or cancellation.
func (p vodProfile) search(ctx context.Context, st tvbox.State, word string) (*vodSearchResult, error) {
	word = strings.TrimSpace(word)
	if word == "" || len(word) > 512 {
		return nil, errors.New("请输入有效的搜索关键词")
	}
	subs := slices.Clone(st.Subscriptions)
	if i := slices.IndexFunc(subs, func(s tvbox.Subscription) bool { return s.ID == st.ActiveSubID }); i > 0 {
		first := subs[i]
		copy(subs[1:i+1], subs[:i])
		subs[0] = first
	}
	var queue, sites []vodSearchJob
	for i, sub := range subs {
		j := vodSearchJob{sub: sub, order: i * vodSearchSites}
		if sub.ID == st.ActiveSubID {
			j.depot, j.active = st.ActiveDepotURL, st.ActiveSiteKey
		}
		queue = append(queue, j)
	}
	budget, cancel := context.WithTimeout(ctx, vodSearchBudget)
	defer cancel()
	replies := make(chan vodSearchReply, vodSearchWorkers)
	r := &vodSearchResult{sources: map[string]vodSource{}}
	var results []vodSearchReply
	running, loading := 0, 0
	for len(queue)+len(sites) > 0 || running > 0 {
		for running < vodSearchWorkers && len(queue)+len(sites) > 0 && budget.Err() == nil {
			// Start returning site hits even if many subscription URLs are slow.
			var j vodSearchJob
			if len(sites) > 0 && (len(queue) == 0 || loading >= vodSearchWorkers/2) {
				j, sites = sites[0], sites[1:]
			} else {
				j, queue = queue[0], queue[1:]
				loading++
			}
			running++
			go func() { replies <- p.searchJob(budget, j, word) }()
		}
		var reply vodSearchReply
		select {
		case reply = <-replies:
			running--
			if reply.job.source.sel == nil {
				loading--
			}
		case <-budget.Done():
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			r.partial = true
			queue, sites = nil, nil
			running = 0
			continue
		}
		if reply.err != nil {
			r.failed++
			continue
		}
		if reply.job.source.sel == nil {
			r.skipped += reply.skipped
			// Round-robin across subscriptions instead of exhausting the first depot.
			sites = append(sites, reply.sites...)
			slices.SortStableFunc(sites, func(a, b vodSearchJob) int { return a.order%vodSearchSites - b.order%vodSearchSites })
			continue
		}
		r.completed++
		if len(reply.items) > 0 {
			results = append(results, reply)
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	slices.SortFunc(results, func(a, b vodSearchReply) int { return a.job.order - b.job.order })
	var items []searchResult
	for _, reply := range results {
		r.sources[strconv.Itoa(reply.job.order)] = reply.job.source
		items = append(items, reply.items...)
	}
	r.groups = aggregateSearchGroups(items)
	rankTVBoxGroups(r.groups, word)
	return r, nil
}

type vodSearchView struct {
	query  *ui.Signal[string]
	result *ui.Signal[*vodSearchResult]
	group  *ui.Signal[*searchGroup]
}

func (m *vodManager) searchView(view vodSearchView, open func(vodHit, []vodHit)) {
	m.searchPanel(view, open, false)
}

func (m *vodManager) searchPanel(view vodSearchView, open func(vodHit, []vodHit), related bool) {
	t := m.task
	query, result, group := view.query, view.result, view.group
	ui.Dynamic(func() {
		r, g := result.Get(), group.Get()
		if g != nil {
			ui.Button("返回搜索结果").Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); group.Set(nil) })
			ui.Text(g.items[0].Title).Style(titleStyle)
			hits := r.hits(*g)
			vodRows(hits, func(h vodHit) {
				ui.Button(strings.TrimSpace(h.item.SourceName + "  " + h.item.Year)).Style(touchStyle).Disabled(t.busy).OnClick(func() { open(h, hits) })
			})
			return
		}
		if !related {
			ui.Button("返回订阅管理").Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); m.searching.Set(false) })
			ui.Text("跨订阅搜索").Style(titleStyle)
			ui.Text("在当前账号保存的点播订阅中搜索，每个订阅最多查询 24 个站点。仅调用已授权的插件。").Style(mutedStyle)
			ui.TextInput(query).Placeholder("输入影片名称").ReadOnly(t.busy).Style(s.Width(s.Fill))
			ui.Button("搜索全部订阅").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
				word, st := query.Peek(), *m.state.Peek()
				m.run(20*time.Second, func(ctx context.Context) (func(), error) {
					res, err := m.profile.search(ctx, st, word)
					return func() { result.Set(res) }, err
				})
			})
		}
		if r == nil {
			return
		}
		summary := fmt.Sprintf("%d 部影片 · 已搜索 %d 个站点", len(r.groups), r.completed)
		if r.failed > 0 {
			summary += fmt.Sprintf(" · %d 项失败", r.failed)
		}
		if r.skipped > 0 {
			summary += fmt.Sprintf(" · 跳过 %d 个站点", r.skipped)
		}
		if r.partial {
			summary += " · 已超时，保留已完成结果"
		}
		ui.Text(summary).Style(mutedStyle)
		vodRows(r.groups, func(g searchGroup) {
			label := strings.TrimSpace(g.items[0].Title + "  " + g.items[0].Year)
			ui.Button(fmt.Sprintf("%s · %d 个片源", label, len(g.items))).Style(touchStyle).Disabled(t.busy).OnClick(func() { group.Set(&g) })
		})
	})
}
