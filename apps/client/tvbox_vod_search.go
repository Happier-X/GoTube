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
	"github.com/egoist/mygo"
)

const (
	vodSearchSites   = 48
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
	hit           vodHit
	detail        *tvbox.VodDetail
	alternatives  []vodHit
	legacySiteKey string
}

func (f *vodFilm) hasEpisodes() bool {
	return slices.ContainsFunc(f.detail.Routes, func(line tvbox.PlayRoute) bool {
		return len(line.Episodes) > 0
	})
}

// Before the first episode is available there is no episode label to match.
// Only replace the detail page after verifying the title and year or Douban ID.
func (p vodProfile) findPlayableFilm(ctx context.Context, st tvbox.State, original *vodFilm) (*vodFilm, error) {
	hits := activeVODHits(st, original.alternatives)
	if len(hits) == 0 {
		result, err := p.search(ctx, original.hit.searchState(st), original.hit.item.Title)
		if err != nil {
			return nil, err
		}
		for _, group := range result.groups {
			hits = append(hits, result.hits(group)...)
		}
	}
	tried := 0
	for _, hit := range hits {
		if ctx.Err() != nil || tried >= 8 {
			break
		}
		if hit.source.watchKey() == original.hit.source.watchKey() && hit.item.ID == original.hit.item.ID ||
			!compatibleTitle(original.hit.item, hit.item) {
			continue
		}
		tried++
		req, cancel := context.WithTimeout(ctx, androidSourceTimeout)
		next, err := p.film(req, hit)
		cancel()
		if err == nil && ctx.Err() == nil && next.hasEpisodes() && sameAndroidTitle(original.hit.item, next.hit.item) {
			next.alternatives = hits
			return next, nil
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errors.New("未找到能确认是同一部影片且有分集的片源，请手动选择其他站点")
}

func vodIdentity(v tvbox.Vod) searchResult {
	id, err := strconv.ParseInt(v.DoubanID, 10, 64)
	if err != nil {
		id = 0
	}
	return searchResult{ID: v.ID, Title: v.Title, Year: v.Year, TypeName: v.TypeName, DoubanID: id, Poster: v.CoverURL, Remarks: v.Remarks}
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
	item := fillIdentity(vodIdentity(d.Vod), h.item)
	if compatibleTitle(item, h.item) {
		d.UseInlineRoutes(q.inline)
	}
	q.inline = nil
	h.item = item
	return &vodFilm{hit: h, detail: d}, nil
}

type vodFileHit struct {
	lib   tvbox.RemoteLibrary
	entry tvbox.RemoteEntry
}

type vodSearchResult struct {
	files                      []vodFileHit
	total, done                int
	loaded, subscriptions      int
	libraries, librariesDone   int
	groups                     []searchGroup
	sources                    map[string]vodSource
	completed, failed, skipped int
	missingGrant, nativeFailed int
	abiFailed, cacheFailed     int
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
	library       tvbox.RemoteLibrary
	sub           tvbox.Subscription
	depot, active string
	order         int
	source        vodSource
}
type vodSearchReply struct {
	files   []vodFileHit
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
	// The first local JAR request includes the download shared by its sites.
	if site.Type == tvbox.SiteSpider && vodEngine(site) == "" && p.api != nil &&
		p.api.direct != nil && p.api.direct.localJarSession != 0 {
		timeout = vodSearchBudget
	}
	if site.Timeout > 0 && site.Timeout < 15 {
		timeout = time.Duration(site.Timeout) * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if j.library.BaseURL != "" {
		page := libraryPage{lib: j.library, dir: "/", keyword: word}
		hc := p.http
		if privateLibrary(j.library) {
			hc = newCMSHTTP()
			defer hc.CloseIdleConnections()
		}
		if out.err = page.restore(p.dir, hc, mygo.Secrets); out.err == nil {
			_, out.err = page.fetch(ctx, hc, "")
		}
		if ctx.Err() != nil {
			out.err = ctx.Err()
		}
		if out.err == nil {
			for _, entry := range page.items {
				if !entry.IsDir {
					out.files = append(out.files, vodFileHit{j.library, entry})
				}
				if len(out.files) == 100 {
					break
				}
			}
		}
		return
	}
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
	out.job.source.page.inline = result.InlineRoutes()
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
	// Automatic source recovery never queries libraries or records history.
	return p.searchStream(ctx, st, word, nil, nil)
}

func (p vodProfile) searchStream(ctx context.Context, st tvbox.State, word string, libraries []tvbox.RemoteLibrary, update func(*vodSearchResult)) (*vodSearchResult, error) {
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
	for _, lib := range libraries {
		if clean, err := cleanLibraryRef(lib); err == nil {
			sites = append(sites, vodSearchJob{library: clean})
		}
	}
	budget, cancel := context.WithTimeout(ctx, vodSearchBudget)
	defer cancel()
	replies := make(chan vodSearchReply, vodSearchWorkers)
	r := vodSearchResult{subscriptions: len(subs), libraries: len(sites)}
	var results []vodSearchReply
	// Publish the first hit immediately, then batch bursts of site replies.
	var tick <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	dirty, shown := false, false
	flush := func() {
		update(r.snapshot(results, word))
		dirty = false
		shown = len(results)+len(r.files) > 0
		if timer == nil {
			timer = time.NewTimer(120 * time.Millisecond)
		} else {
			timer.Reset(120 * time.Millisecond)
		}
		tick = timer.C
	}
	if update != nil {
		flush()
	}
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
		case <-tick:
			tick = nil
			if dirty {
				flush()
			}
			continue
		case reply = <-replies:
			running--
			if reply.job.library.BaseURL != "" {
				r.librariesDone++
			} else if reply.job.source.sel == nil {
				loading--
				r.loaded++
			} else {
				r.done++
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
			switch {
			case errors.Is(reply.err, errVODPlugin):
				r.missingGrant++
			case errors.Is(reply.err, spiderIssue("native")):
				r.nativeFailed++
			case errors.Is(reply.err, spiderIssue("native_cache")):
				r.cacheFailed++
			case errors.Is(reply.err, spiderIssue("abi")):
				r.abiFailed++
			}
		} else if reply.job.library.BaseURL != "" {
			r.files = append(r.files, reply.files...)
		} else if reply.job.source.sel == nil {
			r.total += len(reply.sites)
			r.skipped += reply.skipped
			// Round-robin across subscriptions instead of exhausting the first depot.
			sites = append(sites, reply.sites...)
			slices.SortStableFunc(sites, func(a, b vodSearchJob) int { return a.order%vodSearchSites - b.order%vodSearchSites })
		} else {
			r.completed++
			if len(reply.items) > 0 {
				results = append(results, reply)
			}
		}
		dirty = true
		if update != nil && (tick == nil || !shown && len(results)+len(r.files) > 0) {
			flush()
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return r.snapshot(results, word), nil
}

func (r vodSearchResult) snapshot(results []vodSearchReply, word string) *vodSearchResult {
	r.sources = make(map[string]vodSource, len(results))
	r.files = slices.Clone(r.files)
	slices.SortFunc(results, func(a, b vodSearchReply) int { return a.job.order - b.job.order })
	var items []searchResult
	for _, reply := range results {
		r.sources[strconv.Itoa(reply.job.order)] = reply.job.source
		items = append(items, reply.items...)
	}
	r.groups = aggregateSearchGroups(items)
	rankTVBoxGroups(r.groups, word)
	return &r
}

func (r *vodSearchResult) progress() string {
	s := fmt.Sprintf("订阅 %d/%d · 站点 %d/%d", r.loaded, r.subscriptions, r.done, r.total)
	if r.libraries > 0 {
		s += fmt.Sprintf(" · 媒体库 %d/%d", r.librariesDone, r.libraries)
	}
	return s
}

func (r *vodSearchResult) offerBuiltinSearch() bool {
	return len(r.groups) == 0 && len(r.files) == 0 && (r.nativeFailed > 0 || r.abiFailed > 0 || r.cacheFailed > 0)
}

func (r *vodSearchResult) summary() string {
	summary := fmt.Sprintf("%d 部影片 · 已搜索 %d 个站点", len(r.groups), r.completed)
	if r.libraries > 0 {
		summary += fmt.Sprintf(" · %d 个媒体库文件", len(r.files))
	}
	if r.failed > 0 {
		summary += fmt.Sprintf(" · %d 项失败", r.failed)
	}
	if r.missingGrant > 0 {
		summary += fmt.Sprintf(" · %d 个站点未匹配插件授权，请联系管理员核对订阅", r.missingGrant)
	}
	if r.cacheFailed > 0 {
		summary += fmt.Sprintf(" · %d 个站点的 Guard 加载失败，插件进程无法写入缓存", r.cacheFailed)
	}
	if r.nativeFailed > 0 {
		summary += fmt.Sprintf(" · %d 个站点的原生组件不可用", r.nativeFailed)
	}
	if r.abiFailed > 0 {
		summary += fmt.Sprintf(" · %d 个站点的原生库与设备架构不匹配", r.abiFailed)
	}
	if r.skipped > 0 {
		summary += fmt.Sprintf(" · 跳过 %d 个站点", r.skipped)
	}
	if r.partial {
		summary += " · 已超时，保留已完成结果"
	}
	return summary
}
