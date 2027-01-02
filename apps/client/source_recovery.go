package main

import (
	"context"
	"maps"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type androidRecoveryHooks struct {
	qualityFloor int
	stepDown     func(int) bool
	// Shared by quality changes within this episode, never written to history
	// until the decoder confirms the seek.
	pendingSeek *time.Duration
	// Retain explicit navigation after the seek lands and across quality changes.
	manualTarget              *time.Duration
	manualDuration            time.Duration
	picking                   *ui.Signal[bool]
	skip                      *ui.Signal[playbackSkip]
	started                   func()
	afterAdvance, interrupted func()
	stalled                   func(time.Time)
	prepared                  *preparedEpisode
	fail                      func(reason string, automatic bool)
	warm, quiet               func()
	watch                     func(time.Time)
	manual                    *androidRecoverySession
	rate                      *ui.Signal[int]
}

func (h *androidRecoveryHooks) advanced() {
	if fn := h.started; fn != nil {
		h.started = nil
		fn()
	}
	if fn := h.afterAdvance; fn != nil {
		h.afterAdvance = nil
		fn()
	}
}

type androidPlayAttempt struct {
	providerEpisode int
	startedAt       time.Time
	prepared        *preparedEpisode
	detail          *searchResult
	media           string
	generation      uint64
	message         string
	failed          bool
}

// The visible route owns this session. Only immutable request inputs leave
// the UI thread. Search spans attempts until playback actually advances.
type androidRecoverySession struct {
	share       driveShare
	shareSource string
	androidSourceRecovery
	watch                                            *watchResume
	choice                                           *watchChoice
	skip                                             *ui.Signal[playbackSkip]
	cancelSkip                                       context.CancelFunc
	startupSince, alternateSince                     time.Time
	playerSince                                      time.Time
	page                                             context.Context
	client                                           *apiClient
	original, identity                               searchResult
	previousSource                                   *searchResult
	lastPlaying                                      *searchResult
	special, loadSkip, disableAuto, suppressPrepared bool
	seed, rows                                       []searchResult
	failures                                         []string
	direct                                           androidPlayAttempt
	waiting, searched, primaryPending                bool
	earlyBackup                                      string
	searchCancel                                     context.CancelFunc
	searchID                                         uint64
	cancelWork                                       context.CancelFunc
	budget, slow                                     *time.Timer
	deadline                                         time.Time
	pending                                          map[string]bool
	work                                             context.Context

	post            func(func())
	active, visible func() bool
	show            func(androidPlayAttempt)
	takePrepared    func(searchResult, int) *preparedEpisode
	tryPanda        func()
}

func (r *androidRecoverySession) valid(generation uint64) bool {
	return r.page.Err() == nil && r.visible() && generation == r.generation
}
func (r *androidRecoverySession) allowed() bool {
	return r.client.inPlaybackScope(r.original.Source, r.special)
}
func (r *androidRecoverySession) request(ctx context.Context, cancel context.CancelFunc, work func(context.Context, *apiClient) func()) {
	go func() {
		defer cancel()
		apply := work(ctx, r.client)
		if ctx.Err() != context.Canceled {
			r.post(apply)
		}
	}()
}
func (r *androidRecoverySession) stopSearch() {
	r.searchID++
	if r.searchCancel != nil {
		r.searchCancel()
		r.searchCancel = nil
	}
}

func (r *androidRecoverySession) quiet() {
	if r.searchCancel != nil {
		r.stopSearch()
	}
	if r.budget != nil {
		r.budget.Stop()
		r.budget = nil
		r.deadline = time.Time{}
	}
}

func (r *androidRecoverySession) stopWork() {
	if r.cancelWork != nil {
		r.cancelWork()
	}
	if r.slow != nil {
		r.slow.Stop()
		r.slow = nil
	}
	for k := range r.pending {
		delete(r.tried, k)
	}
	clear(r.pending)
	r.waiting = false
	r.primaryPending = false
	r.earlyBackup = ""
}

func (r *androidRecoverySession) close() {
	r.stopSkip()
	r.stopWork()
	r.stopSearch()
	if r.budget != nil {
		r.budget.Stop()
	}
}

func (r *androidRecoverySession) finish(reason string) {
	r.stopSkip()
	r.cancelTiming()
	r.stopWork()
	r.quiet()
	r.generation++
	if len(r.failures) > 0 {
		reason += "\n" + strings.Join(r.failures[max(0, len(r.failures)-6):], "\n")
	}
	r.show(androidPlayAttempt{message: reason, failed: true})
}

func (r *androidRecoverySession) arm(since time.Time) {
	if r.budget != nil {
		return
	}
	until := since.Add(androidRecoveryLimit)
	r.deadline = until
	r.budget = time.AfterFunc(time.Until(until), func() {
		r.post(func() {
			if r.valid(r.generation) && r.deadline == until {
				r.completeAlternate(false)
				r.finishFailure("本轮等待已达上限，请重试或手动换源。")
			}
		})
	})
}

func (r *androidRecoverySession) candidates() []searchResult {
	if !r.allowed() {
		return nil
	}
	items := rankedSourceCandidates(r.identity, r.index, r.rows, r.choice != nil && (r.choice.record.Index <= 0 || r.choice.extrasBefore > 0))
	r.client.speeds.rank(items)
	return items
}

func (r *androidRecoverySession) discover() {
	if r.searchCancel != nil || r.searched || r.disabled || !r.allowed() {
		return
	}
	ctx, cancel := context.WithDeadline(r.page, r.deadline)
	r.searchCancel = cancel
	r.searchID++
	id, anchor, index := r.searchID, r.identity, r.index
	current := func() bool { return r.searchID == id && r.valid(r.generation) && r.active() }
	go func() {
		defer cancel()
		err := r.client.discoverAndroid(ctx, anchor, index, r.special, func(meta searchResult, batch []searchResult) {
			r.post(func() {
				if !current() || !r.allowed() {
					return
				}
				if !identifiable(r.identity) && identifiable(meta) {
					r.identity = meta
				}
				r.rows = append(r.rows, batch...)
				r.pump()
			})
		})
		r.post(func() {
			if !current() {
				return
			}
			r.searchCancel = nil
			r.searchID++
			r.searched = true
			if err != nil {
				r.failures = append(r.failures, "查找其他片源未完成")
			}
			r.pump()
		})
	}()
}

func (r *androidRecoverySession) warm() {
	if r.disabled || !r.allowed() || !r.active() {
		return
	}
	r.arm(time.Now())
	if _, ok := r.next(r.candidates()); !ok && !r.searched {
		r.discover()
	}
}

// Apply the slot selected by this request, keeping the original resume time.
func (r *androidRecoverySession) alignEpisode(d searchResult, providerEpisode int) {
	if providerEpisode > 0 && providerEpisode-1 != r.index {
		r.identity, r.index = d, providerEpisode-1
	}
}

func (r *androidRecoverySession) mount(result androidResolved, alternate bool, startedAt time.Time) {
	r.choice = nil
	if result.watchStart != nil {
		r.identity, r.index, r.position = result.detail, result.watchStart.index, result.watchStart.seconds
	}
	if !r.startupSince.IsZero() {
		r.playerSince = time.Now()
	}
	r.stopWork()
	generation := r.begin(result.detail)
	r.media[androidMediaKey(result.media)] = true
	if alternate {
		r.alignEpisode(result.detail, result.providerEpisode)
		// Only the winning backup needs per-title preferences.
		r.prepareSkip(result.detail)
		r.alternateSince = startedAt
		r.alternates++
	}
	r.show(androidPlayAttempt{detail: &result.detail, media: result.media, generation: generation, startedAt: startedAt})
}

func (r *androidRecoverySession) rememberShare(item searchResult, result androidResolved) {
	if result.share.link != "" && r.share.link == "" && !r.special {
		r.share, r.shareSource = result.share, item.Source
	}
}
func (r *androidRecoverySession) rememberFailure(item searchResult, result androidResolved) {
	r.rememberShare(item, result)
	if result.direct != "" && r.direct.detail == nil {
		r.direct = androidPlayAttempt{detail: &result.detail, media: result.direct, providerEpisode: result.providerEpisode}
	}
	r.failures = append(r.failures, searchSource(item)+" · "+result.problem)
}

// A full address timeout happens before a player exists. Do not penalize a
// cancelled race, a truncated recovery budget, or a request on a previous network.
func (r *androidRecoverySession) recordAddressTimeout(ctx context.Context, item searchResult, started time.Time) {
	deadline, ok := ctx.Deadline()
	if !ok || deadline.Sub(started) < androidSourceTimeout || ctx.Err() != context.DeadlineExceeded ||
		r.special || r.disabled || !r.active() || !r.allowed() {
		return
	}
	r.client.recordStart(item, started, true)
}

func (r *androidRecoverySession) recordResolutionFailure(ctx context.Context, item searchResult, started time.Time, result androidResolved) {
	if result.sourceFailed && ctx.Err() != context.DeadlineExceeded && !r.disabled && !r.special && r.active() && r.allowed() {
		r.client.recordStart(item, started, true)
		return
	}
	r.recordAddressTimeout(ctx, item, started)
}

func (r *androidRecoverySession) pump() {
	if !r.waiting {
		return
	}
	if !r.allowed() || !r.active() {
		r.finish("当前无法继续自动换源。")
		return
	}
	options := r.candidates()
	limit := androidDetailConcurrency
	if r.primaryPending {
		limit--
	}
	for len(r.pending) < limit {
		item, ok := r.next(options)
		// Before the normal deadline, only the preselected backup can run.
		// Its failure must not trigger broader discovery while the primary runs.
		if r.primaryPending && r.earlyBackup != "" && (!ok || detailPath(item.Source, item.ID) != r.earlyBackup) {
			return
		}
		if !ok {
			if len(r.pending) > 0 {
				return
			}
			if !r.searched {
				r.discover()
			} else if !r.primaryPending {
				if !identifiable(r.identity) {
					r.finishFailure("缺少可核对的影片信息，无法安全换源。")
				} else if r.tryPanda != nil {
					try := r.tryPanda
					r.tryPanda = nil
					try()
				} else {
					r.finishFailure("没有更多可自动尝试的片源。")
				}
			}
			return
		}
		key := detailPath(item.Source, item.ID)
		r.pending[key], r.tried[key] = true, true
		generation, anchor, index := r.generation, r.identity, r.index
		choice := r.choice
		startedAt := time.Now()
		ctx, cancel := context.WithTimeout(r.work, androidSourceTimeout)
		r.request(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			var initial *watchDetail
			if choice != nil && c.inPlaybackScope(item.Source, r.special) {
				d, err := c.playbackEpisodeList(ctx, item, -1)
				initial = &watchDetail{detail: d, err: err, choice: choice}
			}
			result := c.resolvePlayback(ctx, item, anchor, index, true, r.special, initial)
			return func() {
				if !r.valid(generation) || !r.waiting {
					return
				}
				delete(r.pending, key)
				if !r.allowed() || !r.client.inPlaybackScope(item.Source, r.special) || !r.active() {
					r.finish("自动换源已暂停，请重试。")
					return
				}
				if result.problem == "" && r.media[androidMediaKey(result.media)] {
					result.problem = "与已失败的播放地址重复"
				}
				if result.problem == "" {
					r.mount(result, true, startedAt)
					return
				}
				r.recordResolutionFailure(ctx, item, startedAt, result)
				r.rememberFailure(item, result)
				r.pump()
			}
		})
	}
}

func (r *androidRecoverySession) recoverPanda(p vodProfile, a *app) {
	generation, anchor, index := r.generation, r.identity, r.index
	r.request(r.work, r.cancelWork, func(ctx context.Context, _ *apiClient) func() {
		defer p.http.CloseIdleConnections()
		cursor, ok := p.pandaEpisode(ctx, anchor, index)
		return func() {
			if !r.valid(generation) || !r.waiting || !r.active() {
				return
			}
			if !ok {
				r.finishFailure("没有更多可自动尝试的片源。")
				return
			}
			key := a.vodNav.push(vodPageEntry{cursor: cursor, at: time.Duration(r.position) * time.Second})
			a.router.Replace("/play/local/" + key + "/vod/start")
		}
	})
}

// An accepted URL may still fail in the decoder. Race the remaining
// verified lines against other sources using one existing recovery slot.
func (r *androidRecoverySession) tryLocalLine(item searchResult) {
	index, generation := r.index, r.generation
	cms := len(item.cmsBackup[index]) > 0 && hasPlaybackEpisode(item, index) && !item.ProxyMode && len(item.PlaybackURLs) == 0
	if r.special || !r.client.inPlaybackScope(item.Source, false) {
		return
	}
	if cms && !r.client.cmsBackupAllowed(item) {
		return
	}
	if !cms {
		if item.spiderNext <= 0 {
			return
		}
		if _, ok := item.spiderRoute(index, item.spiderNext); !ok && !item.spiderQuality.available(index) {
			return
		}
	}
	const slot = "local-source-line"
	r.pending[slot] = true
	failed := maps.Clone(r.media)
	d := cloneCMS([]searchResult{item})[0]
	started := time.Now()
	ctx, cancel := context.WithTimeout(r.work, androidSourceTimeout)
	r.request(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
		var err error
		if cms {
			err = c.resolveCMSBackup(ctx, &d, index, failed)
		} else {
			err = c.resolveSpiderRoutes(ctx, &d, index, d.spiderNext, failed)
		}
		result := androidResolved{detail: d}
		if err != nil {
			result.problem = playbackFailure(err, "备用线路解析失败")
			if share, ok := err.(driveShare); ok {
				result.share = share
				result.problem = share.Error()
			}
		} else {
			result.media = c.playableVOD(ctx, &d, index)
			result.problem = mediaURLProblem(result.media, c.base)
		}
		return func() {
			if !r.valid(generation) || !r.waiting {
				return
			}
			delete(r.pending, slot)
			if !r.active() || !r.allowed() || !c.inPlaybackScope(item.Source, false) || (!cms && !c.spiderEnabled()) || (cms && !c.cmsBackupAllowed(item)) {
				r.pump()
				return
			}
			if result.problem == "" && !r.media[androidMediaKey(result.media)] {
				r.mount(result, true, started)
				return
			}
			if result.problem != "" {
				r.rememberFailure(item, result)
			}
			r.pump()
		}
	})
}

// Only a header-free HTTPS playlist routed locally for filtering has an
// original in relayMaster. Keep the same episode, position and recovery budget.
// The unwrapped URL is not a registered relay, so it cannot retry itself.
func (r *androidRecoverySession) retryFilteredStart(attempt androidPlayAttempt, started bool) bool {
	if started || attempt.prepared != nil || attempt.detail == nil || attempt.detail.live ||
		attempt.detail.ProxyMode || r.special || !r.valid(attempt.generation) || !r.active() ||
		!r.allowed() || !r.client.inPlaybackScope(attempt.detail.Source, false) {
		return false
	}
	original := relayMaster(attempt.media)
	if original == attempt.media || !cmsMediaURL(original) || mediaURLProblem(original, r.client.base) != "" {
		return false
	}
	attempt.media = original
	attempt.generation = r.begin(*attempt.detail)
	r.show(attempt)
	return true
}

func (r *androidRecoverySession) failed(item searchResult, reason string) {
	r.stopSkip()
	r.completeAlternate(false)
	r.stopWork()
	r.generation++
	r.failures = append(r.failures, searchSource(item)+" · "+reason)
	if previous := r.previousSource; previous != nil && !r.disableAuto && r.client.inPlaybackScope(previous.Source, false) {
		r.previousSource = nil
		r.disabled = false
		r.rows = []searchResult{*previous}
	}
	if r.disabled {
		r.finishFailure("当前分集无法播放，自动换源已关闭。")
		return
	}
	if !r.allowed() || !r.active() {
		r.finish("当前分集无法播放。")
		return
	}
	r.arm(time.Now())
	r.waiting = true
	r.work, r.cancelWork = context.WithDeadline(r.page, r.deadline)
	// Give cached hits a head start. A slow cached detail must not block discovery.
	generation := r.generation
	r.slow = time.AfterFunc(500*time.Millisecond, func() {
		r.post(func() {
			if r.valid(generation) && r.waiting && r.active() {
				if _, ok := r.next(r.candidates()); !ok {
					r.discover()
				}
			}
		})
	})
	r.show(androidPlayAttempt{message: "正在缓冲…"})
	r.tryLocalLine(item)
	r.pump()
}

func (r *androidRecoverySession) load(item searchResult, allowPrepared bool) {
	r.choice = nil
	r.stopSkip()
	r.stopWork()
	startedAt := time.Now()
	r.arm(startedAt)
	generation := r.begin(item)
	r.show(androidPlayAttempt{message: "正在获取播放地址…"})
	if r.watch == nil && allowPrepared && r.takePrepared != nil && !r.suppressPrepared && r.position == 0 {
		if p := r.takePrepared(item, r.index); p != nil {
			r.identity = fillIdentity(p.detail, item)
			r.show(androidPlayAttempt{detail: &p.detail, media: p.media, generation: generation, prepared: p})
			return
		}
	}
	r.prepareSkip(item)
	r.work, r.cancelWork = context.WithDeadline(r.page, r.deadline)
	ctx, cancel := context.WithTimeout(r.work, androidSourceTimeout)
	if r.watch != nil {
		watch := r.watch
		r.watch = nil
		r.startWatch(ctx, cancel, item, generation, startedAt, watch)
		return
	}
	r.hedge(ctx, item, generation, startedAt)
	r.resolvePrimary(ctx, cancel, item, generation, startedAt, nil)
}

func (r *androidRecoverySession) hedge(ctx context.Context, item searchResult, generation uint64, startedAt time.Time) {
	if r.disabled || item.short {
		return
	}
	deadline := startedAt.Add(androidHedgeAfter)
	current := func() bool {
		return r.valid(generation) && ctx.Err() == nil && !r.disabled && r.allowed() && r.active()
	}
	start := func() {
		r.primaryPending, r.waiting = true, true
		r.pump()
	}
	normal := func() {
		r.post(func() {
			if current() {
				r.earlyBackup = ""
				start()
			}
		})
	}
	delay := r.client.speeds.backupDelay(item.Source, time.Now())
	if delay >= androidHedgeAfter || len(r.rows) == 0 || r.special || !time.Now().Before(deadline) {
		r.slow = time.AfterFunc(time.Until(deadline), normal)
		return
	}
	r.slow = time.AfterFunc(time.Until(startedAt.Add(delay)), func() {
		r.post(func() {
			if !r.valid(generation) || ctx.Err() != nil {
				return
			}
			r.slow = time.AfterFunc(time.Until(deadline), normal)
			if !current() || !r.client.canMeasure(item, startedAt) || !time.Now().Before(deadline) {
				return
			}
			backup, ok := r.next(r.candidates())
			if ok && sameAndroidTitle(r.identity, backup) && r.client.speeds.reliableBackup(backup.Source, time.Now()) {
				r.earlyBackup = detailPath(backup.Source, backup.ID)
				start()
			}
		})
	})
}

func (r *androidRecoverySession) resolvePrimary(ctx context.Context, cancel context.CancelFunc, item searchResult, generation uint64, startedAt time.Time, initial *watchDetail) {
	index := r.index
	r.request(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
		result := c.resolvePlayback(ctx, item, item, index, false, r.special, initial)
		return func() {
			if result.problem != "" && r.valid(generation) {
				r.recordResolutionFailure(ctx, item, startedAt, result)
			}
			r.acceptPrimary(item, generation, startedAt, result)
		}
	})
}

func (r *androidRecoverySession) acceptPrimary(item searchResult, generation uint64, startedAt time.Time, result androidResolved) {
	if !r.valid(generation) {
		return
	}
	if result.detail.Source != "" {
		r.alignEpisode(result.detail, result.providerEpisode)
		if !identifiable(r.identity) || compatibleTitle(r.identity, result.detail) {
			r.identity = fillIdentity(result.detail, r.identity)
			if result.providerEpisode > 0 && result.detail.routeEpisodeSlot == result.providerEpisode && result.detail.routeEpisode != "" {
				r.identity.routeEpisode = result.detail.routeEpisode
				r.identity.routeEpisodeSlot = result.providerEpisode
			}
		} else {
			r.identity = result.detail
		}
	}
	if result.problem != "" {
		r.rememberShare(item, result)
		if len(result.detail.cmsBackup[r.index]) > 0 && result.providerEpisode == r.index+1 {
			item = result.detail
		}
		if result.direct != "" {
			r.direct = androidPlayAttempt{detail: &result.detail, media: result.direct, providerEpisode: result.providerEpisode}
		}
		if r.primaryPending {
			r.primaryPending = false
			r.failures = append(r.failures, searchSource(item)+" · "+result.problem)
			if len(item.cmsBackup[r.index]) > 0 && !r.disabled {
				r.tryLocalLine(item)
			}
			r.pump()
		} else {
			r.failed(item, result.problem)
		}
		return
	}
	if item.Source != "directplay" && !r.allowed() {
		r.finish("当前来源不可用。")
		return
	}
	r.mount(result, false, startedAt)
}

func (r *androidRecoverySession) start(suppressAuto bool) {
	r.previousSource = nil
	r.takePreviousSource(suppressAuto)
	r.playerSince = time.Time{}
	r.startupSince, r.alternateSince = time.Now(), time.Time{}
	r.quiet()
	r.disabled = suppressAuto || r.disableAuto
	r.pending = map[string]bool{}
	r.tried, r.media = map[string]bool{}, map[string]bool{}
	r.alternates = 0
	r.searched, r.rows, r.failures = false, nil, nil
	if !r.special {
		// Reuse only the identity. The normal recovery path must fetch
		// fresh detail and verify the episode before mounting it.
		if v := r.lastPlaying; v != nil && !r.disabled && !r.original.short && r.watch == nil &&
			r.client.inPlaybackScope(v.Source, false) && sameAndroidTitle(r.identity, *v) {
			r.rows = append(r.rows, *v)
		}
		for _, v := range r.seed {
			if r.client.inPlaybackScope(v.Source, r.special) {
				r.rows = append(r.rows, v)
			}
		}
		if !identifiable(r.identity) {
			r.identity = historyIdentity(r.identity, r.rows)
		}
	}
	r.share, r.shareSource = driveShare{}, ""
	r.direct = androidPlayAttempt{}
	r.load(r.identity, r.generation == 0)
}

// A title-only hit from the same catalog search may supply its year on
// detail. resolvePlayback still requires a confirmed identity before play.
func (c *apiClient) catalogBackups(original searchResult) []searchResult {
	if original.short || !identifiable(original) || c.scope.special(original.Source) {
		return nil
	}
	fresh := c.catalogPicked == detailPath(original.Source, original.ID) && recent(time.Now(), c.catalogPickedAt, 45*time.Second)
	var rows []searchResult
	for _, v := range c.catalogMatches {
		if v.Source != original.Source && c.inPlaybackScope(v.Source, false) && watchCandidate(v, original) && (fresh || sameAndroidTitle(original, v)) {
			rows = append(rows, v)
		}
	}
	return rows
}

func (a *app) androidPlayPage(original searchResult, index int, position int64, manualSource, resume bool) {
	page, closePage := context.WithCancel(context.Background())
	client, location := a.api, ui.Untrack(a.router.Location)
	special := client.scope.special(original.Source)

	window := ui.Current()
	view := ui.NewSignal(androidPlayAttempt{message: "正在获取播放地址…"})
	prefs := a.store.loadSettings()
	rate := ui.NewSignal(prefs.speedIndex())
	picking := ui.NewSignal(false)
	a.androidPlaybackBackShortcut(picking)
	manual := ui.NewSignalFunc([]searchResult(nil), nil)
	manualStatus := ui.NewSignal("")
	manualSearching := ui.NewSignal(false)

	r := &androidRecoverySession{
		index: index, position: max(0, position),
		page: page, client: client,
		original: original, identity: original,
		special: special, suppressPrepared: manualSource,
		disableAuto: prefs.DisableAutoSource,
		loadSkip:    a.mobileConfig != nil && a.mobileConfig.Peek().StorageType != "" && a.mobileConfig.Peek().StorageType != "localstorage",
		visible:     func() bool { return a.api == client && a.router.Location() == location },
		active:      a.playbackActive, post: a.win.Update,
		show:         func(v androidPlayAttempt) { view.Set(v) },
		takePrepared: a.takePrepared,
	}
	if !r.special && !r.original.short && !r.disableAuto {
		r.tryPanda = func() {
			r.recoverPanda(vodProfile{http: vodHTTP(prefs.VODProxy, false), api: client}, a)
		}
	}
	if a.resultsClient == client && a.results != nil {
		r.seed = a.results.Peek()
	}
	r.seed = append(client.catalogBackups(original), r.seed...)
	if resume && !original.short && original.Source != "directplay" {
		r.watch = &watchResume{filter: prefs.EpisodeFilter}
		if !special {
			r.watch.history = a.episodeHistory
		}
	}
	ui.OnCleanup(func() { closePage(); r.close() })
	retry := func() { r.start(manualSource) }
	var cancelManual context.CancelFunc
	ui.Watch(picking.Get, func(open, _ bool) {
		if !open && cancelManual != nil {
			cancelManual()
			manualSearching.Set(false)
		}
	})
	manualAttempted := false
	findManual := func() {
		if manualSearching.Peek() {
			return
		}
		manualStatus.Set("正在查找可换片源…")
		manualSearching.Set(true)
		refresh := manualAttempted
		manualAttempted = true
		cancelManual = r.lookupManual(r.identity, r.index, refresh, func(result manualResult) {
			if picking.Peek() {
				manual.Set(result.rows)
				manualStatus.Set(result.status())
				manualSearching.Set(!result.done)
			}
		})
	}
	suspend := func() {
		if a.inPip() {
			return
		}
		if cancelManual != nil {
			cancelManual()
			manualSearching.Set(false)
		}
		r.quiet()
		current := view.Peek()
		if !current.failed && current.detail == nil {
			r.finish("已暂停加载，返回后可重试。")
		}
	}
	ui.OnCleanup(mygo.App.OnDidResignActive(suspend))
	if a.pip != nil {
		ui.Watch(a.pip.shown.Get, func(on, _ bool) {
			if !on && !mygo.App.IsActive() {
				suspend()
			}
		})
	}
	ui.Dynamic(func() {
		current := view.Get()
		if current.detail != nil {
			generation := current.generation
			playbackStarted := false
			hooks := &androidRecoveryHooks{prepared: current.prepared, rate: rate, skip: r.skip, picking: picking,
				started: func() {
					playbackStarted = true
					if r.valid(generation) && r.allowed() && !r.special {
						r.previousSource = nil
						r.recordPlayback()
						client.direct.rememberLine(current.detail, r.index, true)
						client.recordStart(*current.detail, current.startedAt, false)
					}
				},
				interrupted: func() {
					if r.valid(generation) {
						r.cancelTiming()
					}
				},
				stalled: func(since time.Time) {
					if r.valid(generation) && r.allowed() && !r.special {
						client.recordStall(*current.detail, since)
					}
				},
				manual: r,
				watch: func(since time.Time) {
					if r.valid(generation) {
						r.arm(since)
					}
				},
				warm: func() {
					if r.valid(generation) {
						r.warm()
					}
				},
				quiet: func() {
					if r.valid(generation) {
						r.quiet()
					}
				},
				fail: func(reason string, automatic bool) {
					if !r.valid(generation) {
						return
					}
					if automatic && r.retryFilteredStart(current, playbackStarted) {
						return
					}
					if automatic && !r.special {
						client.direct.rememberLine(current.detail, r.index, false)
					}
					if automatic && !r.special && current.prepared == nil && !current.startedAt.IsZero() {
						client.recordStart(*current.detail, current.startedAt, true)
					}
					if automatic && current.prepared != nil && !r.disabled && !playbackStarted {
						r.load(r.identity, false)
					} else if automatic {
						r.failed(*current.detail, reason)
					} else {
						r.quiet()
					}
				}}
			a.playBody(current.detail, r.index, r.position, current.media, hooks, func(state videoState) bool {
				if !r.observe(generation, state) {
					return false
				}
				if !state.Checkpoint && state.PositionMS > 0 {
					playbackStarted = true
				}
				return true
			})
			return
		}
		// Snapshot metadata for the picker rendered with this state.
		detail := r.identity
		available := identifiable(detail) && r.allowed()
		var openPicker func()
		if available {
			openPicker = func() {
				if !current.failed {
					r.disabled = true
					r.finish("已转为手动换源。")
				}
				picking.Set(true)
				findManual()
			}
		}
		var retryPlayback func()
		if current.failed {
			retryPlayback = retry
		}
		// Keep navigation and actions accessible in both orientations.
		if !current.failed && !original.short && !a.fullscreen.Get() {
			a.watchLoading(detail.Title, picking)
		} else {
			a.androidPlaybackLoadingHeader(picking)
		}
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Padding(12), s.Gap(8)).Children(func() {
				ui.Text(current.message).Role(ui.RoleStatus)
				if current.failed && !special {
					if share, source := r.share, r.shareSource; share.link != "" && client.inPlaybackScope(source, false) {
						ui.Text("可以在网盘中查看分享内容，可能需要登录。").Style(mutedStyle)
						generation := r.generation
						a.driveLoginButton("用本机伴侣打开"+share.provider, share, func() bool {
							return r.valid(generation) && view.Peek().failed && r.allowed() && client.inPlaybackScope(source, false) && r.share == share
						}, func(uri string) { a.driveStream = uri; a.router.Push("/drive-watch") }, retry)
						ui.Button("从网盘或本机选视频").Style(touchStyle).OnClick(func() { a.router.Push("/drive-video") })
						ui.Button("打开" + share.provider).Style(touchStyle).OnClick(func() {
							if !r.active() || !r.allowed() || !client.inPlaybackScope(source, false) || r.share != share {
								return
							}
							window.OpenURLThen(share.link, func(err error) {
								if err != nil && r.active() && r.share == share {
									next := view.Get()
									if next.failed {
										next.message = "无法打开网盘链接，请检查浏览器或换源。"
										view.Set(next)
									}
								}
							})
						})
					}
					if hint := client.sourceAvailabilityHint(); hint != "" {
						ui.Text(hint).Style(mutedStyle)
						ui.Button("查看播放设置").Style(touchStyle).OnClick(func() { a.router.Push("/settings") })
					}
				}
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					if retryPlayback != nil {
						ui.PrimaryButton("重试播放").Style(touchStyle).OnClick(retryPlayback)
					}
					if openPicker != nil {
						ui.Button("手动换源").Style(touchStyle).OnClick(openPicker)
					}
					if current.failed && r.direct.detail != nil {
						ui.Button("尝试 HTTPS 直连").Style(touchStyle).OnClick(func() {
							if !r.allowed() || !client.inPlaybackScope(r.direct.detail.Source, special) {
								return
							}
							r.arm(time.Now())
							attempt := r.direct
							r.alignEpisode(*attempt.detail, attempt.providerEpisode)
							r.prepareSkip(*attempt.detail)
							attempt.generation = r.begin(*attempt.detail)
							view.Set(attempt)
						})
					}
					if !current.failed && r.waiting && !r.primaryPending {
						ui.Button("取消重试").Style(touchStyle).OnClick(func() {
							r.disabled = true
							r.finish("已停止本次自动换源。")
						})
					}
				})
			})
		})
		if openPicker != nil {
			a.androidWatchPicker(&detail, r.index, picking, ui.NewSignal(true), androidWatchChoices{
				sources: manual, status: manualStatus, searching: manualSearching, findSources: findManual,
				selectEpisode: func(target int) { a.router.Replace(playResultPath(detail, target, 0)) },
				chooseSource: func(item searchResult) {
					item.short = r.original.short
					if target := sourceEpisodeIndex(detail, item, r.index); target >= 0 {
						a.router.Replace(manualSourcePath(item, target, r.position))
					}
				},
			})
		}
	})
	// Let the route r.finish mounting before starting the first request.
	a.win.Update(func() {
		if r.valid(0) {
			r.start(manualSource)
		}
	})
}
