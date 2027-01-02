package main

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var spiderGeneration atomic.Uint64

type cmsPlan struct {
	generation    uint64
	byKey         map[string]*cmsSite
	fromDisk      bool
	Version       int
	Total         int
	Revision      string
	Blocks        []string
	TailBlocks    []string
	Unchanged     bool
	Server        bool
	ServerPlugins []string
	Sources       []cmsSite
	Blocked       []string
	Pages         int
}

func (p *cmsPlan) site(key string) *cmsSite {
	if p.byKey != nil {
		return p.byKey[key]
	}
	// Uninstalled snapshots have not been indexed yet.
	for i := range p.Sources {
		if p.Sources[i].Key == key {
			return &p.Sources[i]
		}
	}
	return nil
}

type directCatalog struct {
	engine                    *desktopEngine
	engineManager             *engineManager
	desktopSite               string
	phoneJS                   *phoneJSAccess
	localJarSession           uint64
	desktop                   bool
	scripts                   map[string]*managedScript
	nativeFailures            pluginFailures
	runSpider                 spiderRunner
	spiderSlots               chan struct{}
	spiderWorkers             int
	spiderPlayback            chan struct{}
	spiderStatus              map[string]spiderReport
	http                      *http.Client
	slots                     chan struct{}
	details                   chan struct{}
	pendingLookups            map[catalogRequest]*catalogFlight
	mu                        sync.Mutex
	planWrites                sync.WaitGroup
	plan                      *cmsPlan
	expires                   time.Time
	loading                   chan struct{}
	cooldown                  map[string]time.Time
	doubanRetry               map[string]time.Time
	cache                     map[string]cmsSnapshot
	cacheLimit                int
	nextCMS, nextPlugin       searchCursor
	ranking                   sourceSpeeds
	wifiReady, preparedPlugin bool
	warmAttempts              int
	warmedDigest              string
	lastWarm                  time.Time
	warmTimer                 *time.Timer
	warmPaused                bool
	stopWarm                  context.CancelFunc
	detailTiming              map[string]detailSample
	networkEpoch              uint64
	lastLine                  spiderLinePreference
}

type searchCursor struct {
	query      string
	visited    map[string]bool
	generation uint64
}

// A ranking change must not move an unvisited source behind a numeric offset.
// The caller holds d.mu. A superseded search can finish but cannot move the cursor.
func (c *searchCursor) begin(query string) (uint64, map[string]bool) {
	c.generation++
	if c.query != query || c.visited == nil {
		c.query = query
		c.visited = make(map[string]bool)
	}
	return c.generation, maps.Clone(c.visited)
}

func (c *searchCursor) visit(generation uint64, key string, total int) {
	if c.generation != generation {
		return
	}
	c.visited[key] = true
	if len(c.visited) == total {
		clear(c.visited)
	}
}

type cmsSnapshot struct {
	hits          uint8
	source        string
	items         []searchResult
	until         time.Time
	firstPlay     time.Time
	searchUntil   time.Time
	usedSearchIDs map[string]bool
	// A successful plugin play permits one switch to a different episode.
	// Only the plugin's episode IDs are reused, never a resolved media URL.
	playedEpisode int
}

func newDirectCatalog() *directCatalog {
	d := &directCatalog{
		spiderSlots:    make(chan struct{}, 3),
		spiderWorkers:  2,
		spiderPlayback: make(chan struct{}, 1),
		http:           newCMSHTTP(),
		slots:          make(chan struct{}, 5),
		details:        make(chan struct{}, androidDetailConcurrency),
		cache:          map[string]cmsSnapshot{},
		cooldown:       map[string]time.Time{},
	}
	d.runSpider = d.nativeSpider
	return d
}

func (c *apiClient) directEnabled() bool {
	return c.direct != nil && c.currentToken() != ""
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
		go c.refreshDirectPlan(context.WithoutCancel(ctx), nil, nil)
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

func (c *apiClient) readDirectPlan(ctx context.Context, first, disk *cmsPlan) (cmsPlan, error) {
	path := "/api/search/plan?plan=2&delta=1&dottedKeys=1"
	if c.spiderEnabled() {
		path += "&" + c.spiderParams()
	}
	var plan cmsPlan
	previous := disk
	if first != nil {
		plan = *first
	} else {
		c.direct.mu.Lock()
		previous = c.direct.plan
		c.direct.mu.Unlock()
		// A search may be the first request after restart, before bootstrap.
		if previous == nil && c.phoneCache != nil {
			disk = c.readPlanDisk()
			previous = disk
		}
		check, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
		defer cancel()
		var err error
		plan, err = requestJSON[cmsPlan](check, c, path+previous.planCheckParams())
		if err != nil {
			return cmsPlan{}, err
		}
		if plan.Unchanged {
			if disk != nil && plan.restoreConfirmedDisk(disk) {
				return plan, nil
			}
			if previous == nil || plan.Version != 2 || plan.Revision == "" || plan.Revision != previous.Revision || plan.Total != len(previous.Sources) {
				return cmsPlan{}, errors.New("片源版本已失效")
			}
			return plan, nil
		}
	}
	if plan.Version != 2 {
		return plan, nil
	}
	if !plan.restoreBlocks(previous, 0) {
		return cmsPlan{}, errPlanBlocks
	}
	for len(plan.Sources) < plan.Total {
		if len(plan.Sources) == 0 || plan.Revision == "" {
			return cmsPlan{}, errors.New("片源列表不完整")
		}
		offset := len(plan.Sources)
		if plan.reusePage(previous, offset) {
			continue
		}
		if err := c.appendPlanPages(ctx, path, &plan, previous); err != nil {
			return cmsPlan{}, err
		}
	}
	plan.TailBlocks = nil
	return plan, nil
}

func (c *apiClient) refreshDirectPlan(ctx context.Context, first, disk *cmsPlan) {
	d := c.direct
	check, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	plan, err := c.readDirectPlan(check, first, disk)
	enabled := c.directEnabled()
	d.mu.Lock()
	defer d.mu.Unlock()
	close(d.loading)
	d.loading = nil
	if enabled && err == nil && plan.Unchanged && d.plan != nil && d.plan.Revision == plan.Revision {
		d.expires = time.Now().Add(2 * time.Minute)
		c.preparePluginLocked()
		return
	}
	if !enabled || err != nil || plan.Unchanged {
		d.cancelLookupsLocked()
		d.plan = nil
		clear(d.scripts)
		clear(d.cache)
		clear(d.cooldown)
		if enabled {
			d.expires = time.Now().Add(15 * time.Second)
		}
		return
	}
	c.installPlanLocked(plan)
}

// The bootstrap response and subsequent refreshes use identical validation.
// Caller holds direct.mu.
func (c *apiClient) installPlanLocked(plan cmsPlan) *cmsPlan {
	d := c.direct
	previous := d.plan
	d.cancelLookupsLocked()
	d.plan = nil
	defer func() {
		if d.plan == nil {
			clear(d.scripts)
		}
	}()
	d.expires = time.Now().Add(2 * time.Minute)
	if len(plan.Sources) == 0 && len(plan.ServerPlugins) == 0 {
		return nil
	}
	legacy := plan.Version == 1 && len(plan.Sources) <= 24
	complete := plan.Version == 2 && len(plan.Sources) == plan.Total
	if !legacy && !complete {
		return nil
	}
	if d.desktop {
		// A previous server can return Android-only plugins. Never execute
		// them on the desktop or let them suppress the server fallback.
		kept := slices.DeleteFunc(slices.Clone(plan.Sources), func(site cmsSite) bool {
			return site.Plugin != nil && (site.Plugin.DevicePin || !managedScriptEngine(site.Plugin.Engine) && !d.engine.allowed(*site.Plugin))
		})
		if len(kept) != len(plan.Sources) {
			plan.Sources = kept
			plan.Total = len(kept)
			plan.Server = true
			plan.Revision = ""
			plan.Blocks = nil
		}
	}
	seen := make(map[string]*cmsSite, len(plan.Sources))
	spiders, pins := c.spiderEnabled(), c.devicePinsEnabled()
	for i := range plan.Sources {
		s := &plan.Sources[i]
		valid := cmsEndpoint.MatchString(s.API)
		if s.Plugin != nil {
			if s.Plugin.DevicePin {
				if !pins {
					return nil
				}
				if s.Plugin.pinSite != c.base {
					s.Plugin.pinSite = c.base
				}
			}
			valid = spiders && s.validSpider()
		}
		if _, exists := seen[s.Key]; len(s.Key) > 64 || !cmsKey.MatchString(s.Key) || !valid || exists || c.scope.special(s.Key) {
			return nil
		}
		seen[s.Key] = s
	}
	plan.byKey = seen
	for key, script := range d.scripts {
		if site := seen[key]; site == nil || site.cacheIdentity() != script.identity {
			delete(d.scripts, key)
		}
	}
	for _, key := range plan.ServerPlugins {
		if plan.Version != 2 || !plan.Server || !spiderKey.MatchString(key) || seen[key] != nil || c.scope.special(key) {
			return nil
		}
	}
	clear(d.nativeFailures)
	plan.generation = spiderGeneration.Add(1)
	d.plan = &plan
	for key, report := range d.spiderStatus {
		if site := seen[key]; site == nil || site.Plugin == nil || site.cacheIdentity() != report.identity {
			delete(d.spiderStatus, key)
		}
	}
	d.reconcilePlanLocked(previous, seen, time.Now())
	clear(d.detailTiming)
	if !plan.fromDisk {
		c.savePlanDiskLocked(d.plan)
	}
	c.preparePluginLocked()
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
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := phoneKey(s.Key, s.cacheIdentity(), field, value)
	d.mu.Lock()
	if p == nil || d.plan != p {
		d.mu.Unlock()
		if s.Plugin != nil {
			return nil, errSpider
		}
		return nil, errCMS
	}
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
	if !refresh && time.Now().Before(cached.until) {
		if cached.hits < 8 {
			cached.hits++
			d.cache[key] = cached
		}
		d.mu.Unlock()
		return cloneCMS(cached.items), nil
	}
	if blocked && !refresh {
		d.mu.Unlock()
		if s.Plugin != nil && report.identity == s.cacheIdentity() && report.issue != nil {
			return nil, report.issue
		}
		return nil, errCMS
	}
	if field == "ids" && ctx.Value(spiderPreloadKey{}) == nil {
		return d.joinLookupLocked(ctx, p, s, field, value, key, refresh)
	}
	// Plugin searches carry a per-scan failure map and a native time budget.
	// Only ordinary CMS searches can safely share work across scans.
	if field == "wd" && s.Plugin == nil && !refresh {
		return d.joinLookupLocked(ctx, p, s, field, value, key, false)
	}
	d.mu.Unlock()
	items, err := d.requestSource(ctx, p, s, field, value)
	d.mu.Lock()
	defer d.mu.Unlock()
	items, err = d.finishLookupLocked(ctx, p, s, field, key, refresh, items, err)
	if field == "wd" && refresh && err == nil {
		// A faster refresh can satisfy the original callers immediately.
		// Detach the old request before cancelling so it cannot overwrite the cache.
		r := catalogRequest{p, key}
		if f := d.pendingLookups[r]; f != nil {
			delete(d.pendingLookups, r)
			f.items = cloneCMS(items)
			f.cancel()
			close(f.done)
		}
	}
	return items, err
}

func (d *directCatalog) searchSite(ctx context.Context, p *cmsPlan, site cmsSite, query string, refresh bool) ([]searchResult, error) {
	items, err := d.lookup(ctx, p, site, "wd", query, refresh)
	base, broaden := ctx.Value(seasonLookupKey{}).(string)
	if site.Plugin == nil || err != nil || !broaden || ctx.Err() != nil {
		return items, err
	}
	wanted := playbackTitleKey(query)
	matches := func(row searchResult) bool { return wanted != "" && playbackTitleKey(row.Title) == wanted }
	if slices.ContainsFunc(items, matches) {
		return items, nil
	}
	series, err := d.lookup(ctx, p, site, "wd", base, refresh)
	if err != nil {
		return nil, err
	}
	var hits []searchResult
	for _, row := range series {
		if matches(row) {
			hits = append(hits, row)
		}
	}
	return hits, nil
}

func (d *directCatalog) requestSource(ctx context.Context, p *cmsPlan, s cmsSite, field, value string) ([]searchResult, error) {
	// A full queue of background searches must never delay a tapped episode.
	slots := d.slots
	if field == "ids" {
		slots = d.details
	}
	if s.Plugin != nil {
		// The native bridge has its own queue. A cold JAR must not occupy
		// any slots needed for ordinary CMS requests.
		request, stop := context.WithTimeout(ctx, 20*time.Second)
		defer stop()
		return d.spiderList(request, s, p, field, value)
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case slots <- struct{}{}:
	}
	defer func() { <-slots }()
	request, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	return d.fetch(request, s, p, field, value)
}

func (d *directCatalog) finishLookupLocked(ctx context.Context, p *cmsPlan, s cmsSite, field, key string, refresh bool, items []searchResult, err error) ([]searchResult, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if d.plan != p {
		return nil, errCMS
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
		for _, urls := range item.cmsBackup {
			for _, raw := range urls {
				size += len(raw.url) + len(raw.flag) + 48
			}
		}
		for i, ep := range item.Episodes {
			size += len(ep) + 32
			if i < len(item.EpisodeTitles) {
				size += len(item.EpisodeTitles[i])
			}
		}
		// spiderList shares one immutable configuration fingerprint across
		// every episode and backup line in this detail response.
		if len(item.spiderEpisodes) > 0 {
			size += len(item.spiderEpisodes[0].pin)
		}
		for _, line := range [][]spiderEpisode{item.spiderEpisodes, item.spiderBackup[0], item.spiderBackup[1]} {
			for _, ep := range line {
				size += len(ep.id) + len(ep.flag) + 48
			}
		}
		if size > 256<<10 {
			delete(d.cache, key)
			return items, nil
		}
	}
	now := time.Now()
	limit := d.cacheLimit
	if limit <= 0 {
		limit = 48
	}
	for len(d.cache) >= limit {
		if _, exists := d.cache[key]; exists && len(d.cache) == limit {
			break
		}
		// Late, empty responses must not evict a result the user can tap.
		victim, priority := "", 4
		var oldest time.Time
		var hits uint8
		for k, entry := range d.cache {
			rank := 2
			switch {
			case !now.Before(entry.until):
				rank = 0
			case len(entry.items) == 0:
				rank = 1
			// A successful plugin play keeps one episode switch available.
			// Late search results shouldn't force another detail request.
			case now.Before(entry.firstPlay) || entry.playedEpisode > 0:
				rank = 3
			}
			if rank < priority || rank == priority && (entry.hits < hits || entry.hits == hits && entry.until.Before(oldest)) {
				hits = entry.hits
				victim, priority, oldest = k, rank, entry.until
			}
		}
		if len(d.cache) == limit && (priority >= 2 && len(items) == 0 || priority == 3 && field == "wd") {
			return items, nil
		}
		delete(d.cache, victim)
	}
	snapshot := cmsSnapshot{source: s.Key, items: cloneCMS(items), until: now.Add(45 * time.Second)}
	// Some plugins return an empty list for transient network failures.
	// Coalesce immediate repeats without hiding recovered results for 45s.
	if field == "wd" && s.Plugin != nil && len(items) == 0 {
		snapshot.until = now.Add(5 * time.Second)
	}
	if field == "ids" && !refresh {
		snapshot.firstPlay = time.Now().Add(15 * time.Second)
	} else if field == "wd" && s.Plugin == nil {
		snapshot.searchUntil = time.Now().Add(15 * time.Second)
	}
	d.cache[key] = snapshot
	return items, nil
}

// Reuse one verified episode list from a CMS search or a prior plugin play.
// Plugin episodes still require a fresh playerContent call for the target ID.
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
	if site := d.plan.site(item.Source); site != nil {
		if site.Plugin != nil {
			key := phoneKey(site.Key, site.cacheIdentity(), "ids", item.ID)
			entry := d.cache[key]
			if entry.playedEpisode == 0 || entry.playedEpisode == index+1 || !now.Before(entry.until) || len(entry.items) != 1 {
				return searchResult{}, false
			}
			detail := entry.items[0]
			if index < 0 || index >= len(detail.spiderEpisodes) || detail.ID != item.ID || detail.Source != item.Source ||
				!sameAndroidTitle(item, detail) || !sameEpisode(item, detail, index) || !hasPlaybackEpisode(detail, index) {
				return searchResult{}, false
			}
			entry.playedEpisode = 0
			d.cache[key] = entry
			return cloneCMS(entry.items)[0], true
		}
		if cached := d.cache[phoneKey(site.Key, site.API, "ids", item.ID)]; now.Before(cached.until) {
			return searchResult{}, false
		}
		var best searchResult
		var newest time.Time
		for k, entry := range d.cache {
			if entry.source != site.Key || !now.Before(entry.searchUntil) || entry.usedSearchIDs[item.ID] {
				continue
			}
			for _, hit := range entry.items {
				if hit.Source != item.Source || hit.ID != item.ID || !sameAndroidTitle(item, hit) || !hasPlaybackEpisode(hit, index) || !sameEpisode(item, hit, index) {
					continue
				}
				if entry.searchUntil.After(newest) {
					best, newest = hit, entry.searchUntil
				}
				// Consume this title across duplicate hits, leaving other titles
				// in the same response eligible for their own first play.
				if entry.usedSearchIDs == nil {
					entry.usedSearchIDs = make(map[string]bool)
				}
				entry.usedSearchIDs[item.ID] = true
				d.cache[k] = entry
				break
			}
		}
		if !newest.IsZero() {
			return cloneCMS([]searchResult{best})[0], true
		}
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
	if spiderKey.MatchString(source) {
		if !c.spiderEnabled() {
			return searchResult{}, errSpider
		}
		p := c.directPlan(ctx)
		if p == nil {
			return searchResult{}, errSpider
		}
		site := p.site(source)
		// A remote runtime can use the same key format as a phone plugin.
		// Never send a local plugin's opaque ID to an unconfirmed service.
		if site == nil && p.Server && slices.Contains(p.ServerPlugins, source) {
			return c.remoteDetail(ctx, source, id, fresh, index)
		}
		if site == nil || site.Plugin == nil {
			return searchResult{}, errSpider
		}
		items, err := c.direct.lookup(ctx, p, *site, "ids", id, fresh)
		if err != nil {
			return searchResult{}, err
		}
		if len(items) == 0 || items[0].ID != id || (index >= 0 && !hasPlaybackEpisode(items[0], index)) {
			return searchResult{}, errCMS
		}
		return items[0], nil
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
	startedAt := time.Now()
	delay, epoch := c.direct.detailDelay(source, startedAt)
	measure := ctx.Value(spiderPreloadKey{}) == nil
	if !measure {
		delay = cmsHeadStart
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	go func() {
		if plan := c.directPlan(ctx); plan != nil && ctx.Err() == nil {
			if site := plan.site(source); site != nil {
				items, err := c.direct.lookup(ctx, plan, *site, "ids", id, fresh)
				if err == nil && len(items) > 0 {
					replies <- response{item: items[0]}
					return
				}
			}
		}
		replies <- response{err: errCMS}
	}()
	started := false
	var relayStarted time.Time
	startRemote := func() {
		if started || ctx.Err() != nil {
			return
		}
		started = true
		relayStarted = time.Now()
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
			if measure && !started {
				c.direct.noteDetail(source, epoch, startedAt, true)
			}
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
				if measure && !result.remote {
					c.direct.noteDetail(source, epoch, startedAt, false)
				} else if measure && result.remote {
					c.direct.noteRelay(source, epoch, relayStarted)
				}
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
	events := make(chan batch, 10)
	send := func(v batch) {
		select {
		case events <- v:
		case <-ctx.Done():
		}
	}
	remote := func(suffix string) error {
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
		return err
	}
	localCtx, stop := context.WithTimeout(ctx, 7*time.Second)
	defer stop()
	spiderCtx, stopSpider := context.WithTimeout(ctx, 15*time.Second)
	defer stopSpider()
	var keys []string
	var cms, plugins []cmsSite
	for _, site := range p.Sources {
		if p.Version == 1 {
			keys = append(keys, site.Key)
		}
		if site.Plugin != nil {
			plugins = append(plugins, site)
		} else {
			cms = append(cms, site)
		}
	}
	// Keep the number of outstanding requests independent of subscription size.
	// Search and detail have separate CMS slots. A cold plugin never blocks CMS.
	d := c.direct
	pending := 0
	start := func(request context.Context, sites []cmsSite, slots int, cursor *searchCursor) {
		if len(sites) == 0 {
			return
		}
		plugin := sites[0].Plugin != nil
		d.mu.Lock()
		if d.plan != p || request.Err() != nil {
			d.mu.Unlock()
			return
		}
		ranking := d.ranking
		generation, visited := cursor.begin(query)
		d.mu.Unlock()
		now := time.Now()
		if len(ranking) > 0 || len(visited) > 0 {
			slices.SortStableFunc(sites, func(a, b cmsSite) int {
				if visited[a.Key] != visited[b.Key] {
					if visited[a.Key] {
						return 1
					}
					return -1
				}
				return cmp.Compare(ranking.cost(a.Key, now), ranking.cost(b.Key, now))
			})
		}
		var queue *pluginQueue
		if plugin {
			queue = newPluginQueue(sites, ranking, visited, now)
			request = context.WithValue(request, pluginScanKey{}, make(pluginFailures))
		}
		workers := min(len(sites), slots)
		pending += workers
		next, active := 0, 0
		// Recheck the Android limit after each completion. Already running
		// requests may finish when the phone switches to power saving.
		ready := sync.NewCond(&d.mu)
		for range workers {
			go func() {
				defer func() { send(batch{local: true, plugin: plugin, done: true}) }()
				for {
					d.mu.Lock()
					for plugin && active >= max(1, d.spiderWorkers) && next < len(sites) && d.plan == p && request.Err() == nil {
						ready.Wait()
					}
					if request.Err() != nil || next == len(sites) || d.plan != p {
						d.mu.Unlock()
						return
					}
					site := sites[next]
					next++
					if plugin {
						site = queue.take()
						active++
					}
					cursor.visit(generation, site.Key, len(sites))
					if next == len(sites) && cursor.generation == generation {
						clear(cursor.visited)
					}
					d.mu.Unlock()
					items, err := d.searchSite(request, p, site, query, refresh)
					if plugin {
						d.mu.Lock()
						queue.finish(site)
						active--
						ready.Broadcast()
						d.mu.Unlock()
					}
					if !plugin && err != nil {
						send(batch{failed: site.Key})
					} else {
						send(batch{items: items, err: err})
					}
				}
			}()
		}
	}
	cmsLeft := min(len(cms), cap(d.slots))
	start(localCtx, cms, cap(d.slots), &d.nextCMS)
	start(spiderCtx, plugins, cap(d.spiderSlots), &d.nextPlugin)
	if p.Server {
		pending++
		suffix := "&directPlan=2&dottedKeys=1"
		if p.Version == 1 {
			suffix = "&local=" + url.QueryEscape(strings.Join(keys, ","))
		}
		go func() { send(batch{done: true, err: remote(suffix)}) }()
	}
	var failed []string
	var lastErr error
	var nativeErr error
	completedSource := false
	found := false
	for pending > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case event := <-events:
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if issue, ok := event.err.(spiderIssue); ok && issue.nativeFailure() {
				nativeErr = event.err
			} else if event.err != nil && (lastErr == nil || isSessionFailure(event.err)) {
				lastErr = event.err
			} else if event.err == nil && event.failed == "" && (!event.local || !event.done) {
				completedSource = true
			}
			if event.failed != "" {
				failed = append(failed, event.failed)
			}
			if event.done {
				pending--
			}
			if event.local && event.done && !event.plugin {
				cmsLeft--
				if cmsLeft == 0 && len(failed) > 0 {
					pending++
					go func() {
						var retryErr error
						for chunk := range slices.Chunk(failed, 24) {
							if ctx.Err() != nil {
								return
							}
							if err := remote("&retryLocal=" + url.QueryEscape(strings.Join(chunk, ","))); err != nil {
								retryErr = err
								if isSessionFailure(err) {
									break
								}
							}
						}
						send(batch{done: true, err: retryErr})
					}()
				}
			}
			if len(event.items) > 0 {
				found = true
				emit(event.items)
			}
		}
	}
	if found {
		return nil
	}
	if lastErr == nil && !completedSource {
		return nativeErr
	}
	return lastErr
}
