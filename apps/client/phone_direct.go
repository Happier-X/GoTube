package main

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

type cmsPlan struct {
	Version int
	Server  bool
	Sources []cmsSite
	Blocked []string
	Pages   int
}

type directCatalog struct {
	runSpider    spiderRunner
	spiderSlots  chan struct{}
	spiderStatus map[string]spiderReport
	http         *http.Client
	slots        chan struct{}
	details      chan struct{}
	mu           sync.Mutex
	plan         *cmsPlan
	expires      time.Time
	loading      chan struct{}
	cooldown     map[string]time.Time
	doubanRetry  map[string]time.Time
	cache        map[string]cmsSnapshot
}
type cmsSnapshot struct {
	items       []searchResult
	until       time.Time
	firstPlay   time.Time
	searchUntil time.Time
}

func newDirectCatalog() *directCatalog {
	return &directCatalog{
		runSpider:   nativeSpider,
		spiderSlots: make(chan struct{}, 2),
		http:        newCMSHTTP(),
		slots:       make(chan struct{}, 5),
		details:     make(chan struct{}, androidDetailConcurrency),
		cache:       map[string]cmsSnapshot{},
		cooldown:    map[string]time.Time{},
	}
}

func (c *apiClient) directEnabled() bool {
	return c.direct != nil && c.currentToken() != "" && (c.playbackSettings == nil || !c.playbackSettings.loadSettings().DisableDirectCMS)
}

// Cache only within the signed-in client, including failures on legacy sites.
func (c *apiClient) directPlan(ctx context.Context) *cmsPlan {
	d := c.direct
	if ctx.Err() != nil || !c.directEnabled() {
		return nil
	}
	d.mu.Lock()
	if time.Now().Before(d.expires) {
		p := d.plan
		d.mu.Unlock()
		return p
	}
	if d.loading == nil {
		d.loading = make(chan struct{})
		// The refresh belongs to the signed-in client. One quick server
		// result must not cancel it for concurrent searches or the next tap.
		go c.refreshDirectPlan(context.WithoutCancel(ctx))
	}
	wait := d.loading
	d.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil
	case <-wait:
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.plan
	}
}

func (c *apiClient) refreshDirectPlan(ctx context.Context) {
	d := c.direct
	check, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	path := "/api/search/plan"
	if c.spiderEnabled() {
		path += "?spider=1&js=1"
	}
	plan, err := requestJSON[cmsPlan](check, c, path)
	enabled := c.directEnabled()
	d.mu.Lock()
	defer d.mu.Unlock()
	close(d.loading)
	d.loading = nil
	d.plan = nil
	if !enabled {
		return
	}
	if err != nil {
		d.expires = time.Now().Add(2 * time.Minute)
		return
	}
	c.installPlanLocked(plan)
}

// The bootstrap response and subsequent refreshes use identical validation.
// Caller holds direct.mu.
func (c *apiClient) installPlanLocked(plan cmsPlan) *cmsPlan {
	d := c.direct
	d.plan = nil
	d.expires = time.Now().Add(2 * time.Minute)
	if plan.Version != 1 || len(plan.Sources) == 0 || len(plan.Sources) > 24 {
		return nil
	}
	seen := map[string]bool{}
	for _, s := range plan.Sources {
		valid := cmsEndpoint.MatchString(s.API)
		if s.Plugin != nil {
			valid = c.spiderEnabled() && s.validSpider()
		}
		if !cmsKey.MatchString(s.Key) || !valid || seen[s.Key] || c.scope.special(s.Key) {
			return nil
		}
		seen[s.Key] = true
	}
	d.plan = &plan
	for key, report := range d.spiderStatus {
		if !slices.ContainsFunc(plan.Sources, func(site cmsSite) bool {
			return site.Key == key && site.Plugin != nil && site.cacheIdentity() == report.identity
		}) {
			delete(d.spiderStatus, key)
		}
	}
	clear(d.cache)
	clear(d.cooldown)
	return d.plan
}

func cloneCMS(items []searchResult) []searchResult {
	out := slices.Clone(items)
	for i := range out {
		out[i].Episodes = slices.Clone(out[i].Episodes)
		out[i].EpisodeTitles = slices.Clone(out[i].EpisodeTitles)
	}
	return out
}
func (d *directCatalog) lookup(ctx context.Context, p *cmsPlan, s cmsSite, field, value string, refresh bool) ([]searchResult, error) {
	key := phoneKey(s.Key, s.cacheIdentity(), field, value)
	d.mu.Lock()
	cached := d.cache[key]
	// Reuse only a recent validated CMS detail response, once. Explicit retries
	// and later episode switches must still resolve the media URL afresh.
	if field == "ids" && refresh && time.Now().Before(cached.firstPlay) {
		cached.firstPlay = time.Time{}
		d.cache[key] = cached
		d.mu.Unlock()
		return cloneCMS(cached.items), nil
	}
	blocked := time.Now().Before(d.cooldown[s.Key])
	report := d.spiderStatus[s.Key]
	d.mu.Unlock()
	if !refresh && time.Now().Before(cached.until) {
		return cloneCMS(cached.items), nil
	}
	if blocked && !refresh {
		if s.Plugin != nil && report.identity == s.cacheIdentity() && report.issue != nil {
			return nil, report.issue
		}
		return nil, errCMS
	}
	// A full queue of background searches must never delay a tapped episode.
	slots := d.slots
	if field == "ids" {
		slots = d.details
	}
	var items []searchResult
	var err error
	if s.Plugin != nil {
		// The native bridge has its own queue. A cold JAR must not occupy
		// any slots needed for ordinary CMS requests.
		request, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		items, err = d.spiderList(request, s, p, field, value)
	} else {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case slots <- struct{}{}:
		}
		defer func() { <-slots }()
		request, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		items, err = d.fetch(request, s, p, field, value)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.plan != p || ctx.Err() != nil {
		return items, err
	}
	if s.Plugin != nil {
		if err == context.Canceled {
			return nil, err
		}
		if err == context.DeadlineExceeded {
			err = spiderIssue("timeout")
		}
		d.recordSpiderLocked(s, err)
		if err != nil && retrySpider(err) {
			delete(d.cooldown, s.Key)
			return nil, err
		}
	}
	if err != nil {
		d.cooldown[s.Key] = time.Now().Add(time.Minute)
		return nil, err
	}
	delete(d.cooldown, s.Key)
	// Avoid holding unusually large manifests in a phone's memory.
	size := 0
	for _, item := range items {
		size += len(item.Title) + len(item.Desc) + len(item.Poster) + len(item.Remarks) + len(item.ID) + 256
		for i, ep := range item.Episodes {
			size += len(ep) + len(item.EpisodeTitles[i]) + 32
		}
		if size > 256<<10 {
			delete(d.cache, key)
			return items, nil
		}
	}
	if len(d.cache) >= 48 {
		for k := range d.cache {
			delete(d.cache, k)
			break
		}
	}
	snapshot := cmsSnapshot{items: cloneCMS(items), until: time.Now().Add(45 * time.Second)}
	if field == "ids" && !refresh {
		snapshot.firstPlay = time.Now().Add(15 * time.Second)
	} else if field == "wd" && s.Plugin == nil {
		snapshot.searchUntil = time.Now().Add(15 * time.Second)
	}
	d.cache[key] = snapshot
	return items, nil
}

// A direct CMS videolist search can already contain the complete episode
// list. Consume the matching snapshot once, and only under the current plan.
func (c *apiClient) takeSearchEpisode(item searchResult, index int) (searchResult, bool) {
	d := c.direct
	if item.short || item.live || item.Source == "directplay" || !identifiable(item) || c.scope.special(item.Source) || !c.directEnabled() {
		return searchResult{}, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	now := time.Now()
	if d.plan == nil || !now.Before(d.expires) {
		return searchResult{}, false
	}
	for _, site := range d.plan.Sources {
		if site.Key != item.Source || site.Plugin != nil {
			continue
		}
		if cached := d.cache[phoneKey(site.Key, site.API, "ids", item.ID)]; now.Before(cached.until) {
			return searchResult{}, false
		}
		var best searchResult
		var newest time.Time
		for k, entry := range d.cache {
			if !now.Before(entry.searchUntil) {
				continue
			}
			for _, hit := range entry.items {
				if hit.Source != item.Source || hit.ID != item.ID || !sameAndroidTitle(item, hit) || !hasPlaybackEpisode(hit, index) || !sameEpisode(item, hit, index) {
					continue
				}
				if entry.searchUntil.After(newest) {
					best, newest = hit, entry.searchUntil
				}
				// Invalidate duplicate search hits too, so retry fetches fresh data.
				entry.searchUntil = time.Time{}
				d.cache[k] = entry
				break
			}
		}
		if !newest.IsZero() {
			return cloneCMS([]searchResult{best})[0], true
		}
		break
	}
	return searchResult{}, false
}

// Give the device a short head start. Once the deadline passes the same
// source can be reached through the server without waiting for a timeout.
const cmsHeadStart = 650 * time.Millisecond

func (c *apiClient) fastDetail(ctx context.Context, source, id string, fresh bool, index int) (searchResult, error) {
	if err := ctx.Err(); err != nil {
		return searchResult{}, err
	}
	if spiderKey.MatchString(source) && c.spiderEnabled() {
		if p := c.directPlan(ctx); p != nil {
			for _, site := range p.Sources {
				if site.Key == source && site.Plugin != nil {
					items, err := c.direct.lookup(ctx, p, site, "ids", id, fresh)
					if err != nil {
						return searchResult{}, err
					}
					if len(items) == 0 || items[0].ID != id || (index >= 0 && !hasPlaybackEpisode(items[0], index)) {
						return searchResult{}, errCMS
					}
					return items[0], nil
				}
			}
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type response struct {
		item   searchResult
		err    error
		remote bool
	}
	replies := make(chan response, 2)
	// Count a cold/expired plan against the same head start as the CMS
	// request. Never use a stale endpoint while the plan is being refreshed.
	timer := time.NewTimer(cmsHeadStart)
	defer timer.Stop()
	go func() {
		if plan := c.directPlan(ctx); plan != nil && ctx.Err() == nil {
			for _, site := range plan.Sources {
				if site.Key != source {
					continue
				}
				items, err := c.direct.lookup(ctx, plan, site, "ids", id, fresh)
				if err == nil && len(items) > 0 {
					replies <- response{item: items[0]}
					return
				}
				break
			}
		}
		replies <- response{err: errCMS}
	}()
	started := false
	startRemote := func() {
		if started || ctx.Err() != nil {
			return
		}
		started = true
		go func() {
			item, err := c.remoteDetail(ctx, source, id, fresh, index)
			replies <- response{item, err, true}
		}()
	}
	var remote response
	for received := 0; received < 2; {
		select {
		case <-ctx.Done():
			return searchResult{}, ctx.Err()
		case <-timer.C:
			startRemote()
		case result := <-replies:
			if ctx.Err() != nil {
				return searchResult{}, ctx.Err()
			}
			received++
			if (result.item.Source != "" && result.item.Source != source) || (result.item.ID != "" && result.item.ID != id) {
				result.item = searchResult{}
				result.err = errCMS
			}
			if result.err == nil && len(result.item.Episodes) > 0 && (index < 0 || hasPlaybackEpisode(result.item, index)) {
				return result.item, nil
			}
			if result.remote {
				remote = result
			} else {
				startRemote()
			}
		}
	}
	return remote.item, remote.err
}

// Only the coordinator invokes emit. A search may be driving the UI or
// an automatic source switch, both of which expect serialized callbacks.
func (c *apiClient) hybridSearch(ctx context.Context, p *cmsPlan, query string, fresh, refresh, stream bool, emit func([]searchResult)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	type batch struct {
		items               []searchResult
		failed              string
		local, done, plugin bool
		err                 error
	}
	events := make(chan batch, len(p.Sources)+2)
	send := func(v batch) {
		select {
		case events <- v:
		case <-ctx.Done():
		}
	}
	remote := func(suffix string) {
		forward := func(items []searchResult) { send(batch{items: items}) }
		var err error
		if stream {
			err = c.remoteStream(ctx, query, false, fresh, refresh, suffix, forward)
		} else {
			var items []searchResult
			items, err = c.remoteSearch(ctx, query, false, fresh, refresh, suffix)
			if err == nil {
				forward(items)
			}
		}
		send(batch{done: true, err: err})
	}
	localCtx, stop := context.WithTimeout(ctx, 7*time.Second)
	defer stop()
	spiderCtx, stopSpider := context.WithTimeout(ctx, 15*time.Second)
	defer stopSpider()
	keys := make([]string, 0, len(p.Sources))
	cmsLeft := 0
	for _, site := range p.Sources {
		keys = append(keys, site.Key)
		request := localCtx
		if site.Plugin != nil {
			request = spiderCtx
		} else {
			cmsLeft++
		}
		go func() {
			items, err := c.direct.lookup(request, p, site, "wd", query, refresh)
			if site.Plugin != nil {
				send(batch{local: true, plugin: true, items: items, err: err})
				return
			}
			if err != nil {
				send(batch{local: true, failed: site.Key})
				return
			}
			send(batch{local: true, items: items})
		}()
	}
	pending, local := 0, len(keys)
	if p.Server {
		pending++
		go remote("&local=" + url.QueryEscape(strings.Join(keys, ",")))
	}
	var failed []string
	var lastErr error
	found := false
	for local > 0 || pending > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event := <-events:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if event.done {
				pending--
				if event.err != nil {
					lastErr = event.err
				}
				continue
			}
			if event.local {
				local--
				if !event.plugin {
					cmsLeft--
				}
				if event.err != nil && lastErr == nil {
					lastErr = event.err
				}
				if event.failed != "" {
					failed = append(failed, event.failed)
				}
				if !event.plugin && cmsLeft == 0 && len(failed) > 0 {
					pending++
					go remote("&retryLocal=" + url.QueryEscape(strings.Join(failed, ",")))
				}
			}
			if len(event.items) > 0 {
				found = true
				emit(event.items)
			}
		}
	}
	if found && !isSessionFailure(lastErr) {
		return nil
	}
	return lastErr
}
