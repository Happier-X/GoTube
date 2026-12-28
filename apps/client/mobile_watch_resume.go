package main

import (
	"context"
	"time"
)

type watchResume struct {
	history *episodeHistory
	filter  episodeFilter
}

type watchDetail struct {
	detail searchResult
	err    error
}

// Start fetching episodes immediately. Progress gets a short head start over
// fallback sources, never a second detail request or a seek after mount.
// Both completions join on the UI thread, scoped to this playback attempt.
func (r *androidRecoverySession) startWatch(ctx context.Context, cancel context.CancelFunc, item searchResult, generation uint64, started time.Time, watch *watchResume) {
	if !r.allowed() {
		cancel()
		r.finish("当前来源不可用。")
		return
	}
	seed := historyIdentity(item, r.seed)
	local, checkpoint := watch.history.latest(&seed)
	special := r.special
	var initial *watchDetail
	var movie *androidResolved
	progressReady := false
	var cloud *libraryEntry

	resolve := func() {
		if initial == nil || !progressReady {
			return
		}
		d := initial.detail
		if initial.err == nil && len(d.Episodes) > 0 && !r.primaryPending &&
			(d.Source == "" || d.Source == item.Source) && (d.ID == "" || d.ID == item.ID) {
			d = fillIdentity(d, item)
			if item.Title == "" || compatibleTitle(item, d) {
				record, _ := watch.history.latest(&d)
				if cloud != nil {
					record = watch.history.reconcile(&d, *cloud)
				}
				target := episodeStartFor(record, len(d.Episodes), watch.filter.hidden(&d))
				if target.index < 0 {
					cancel()
					r.watch = watch
					r.finish("分集已全部屏蔽，请调整分集过滤设置。")
					return
				}
				r.index, r.position = target.index, target.seconds
				// Resolution may rewrite the episode URL on a worker. Only
				// publish its label until the resolved result comes back.
				if r.index < len(d.EpisodeTitles) {
					r.identity.routeEpisode = d.EpisodeTitles[r.index]
				}
			}
		}
		if movie != nil && r.index == 0 {
			if movie.problem != "" {
				r.recordResolutionFailure(ctx, item, started, *movie)
			}
			cancel()
			r.acceptPrimary(item, generation, started, *movie)
			return
		}
		r.resolvePrimary(ctx, cancel, item, generation, started, initial)
	}
	ready := func() {
		progressReady = true
		record := local
		if cloud != nil && (cloud.SaveTime > local.SaveTime || local.Index == 0) {
			record = *cloud
		}
		// The primary may be slow. Backups must also use the resume episode.
		r.index, r.position = max(0, record.Index-1), record.restartOrResume()
		r.hedge(ctx, item, generation, started)
		resolve()
	}

	lookup, stop := context.WithCancel(ctx)
	r.request(lookup, stop, func(ctx context.Context, c *apiClient) func() {
		d, ok := c.takeSearchEpisode(item, max(0, local.Index-1))
		var err error
		if !ok {
			d, err = c.primaryEpisodeList(ctx, item, -1)
		}
		first := &watchDetail{detail: d, err: err}
		// A single playable episode has a known index even before history
		// arrives. Resolve its TVBox address now, but wait to apply the seek.
		var resolved *androidResolved
		if err == nil && len(d.Episodes) == 1 && !watch.filter.hidden(&d)[0] {
			result := c.resolvePlayback(ctx, item, item, 0, false, special, first)
			resolved = &result
		}
		return func() {
			if r.valid(generation) {
				initial, movie = first, resolved
				resolve()
			}
		}
	})
	if local.Index > 0 && (checkpoint.Pending || recent(time.Now(), time.UnixMilli(local.SaveTime), 10*time.Second)) {
		ready()
		return
	}
	check, stopCheck := context.WithTimeout(ctx, 450*time.Millisecond)
	// A transport or scope refresh may stay blocked after cancellation.
	// Bound the UI wait independently and ignore any late progress.
	stopTimeout := context.AfterFunc(check, func() {
		if check.Err() != context.DeadlineExceeded {
			return
		}
		r.post(func() {
			if !progressReady && r.valid(generation) && ctx.Err() == nil {
				ready()
			}
		})
	})
	r.request(check, stopCheck, func(ctx context.Context, c *apiClient) func() {
		entry, err := c.playbackEntry(ctx, item.Source, item.ID, special)
		stopTimeout()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return func() {
			if progressReady || !r.valid(generation) {
				return
			}
			if err == nil {
				cloud = &entry
			}
			ready()
		}
	})
}
