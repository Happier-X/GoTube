package main

import (
	"context"
	"slices"
	"sync"
	"time"
)

type manualSnapshot struct {
	source, id string
	at         time.Time
	rows       []searchResult
}

type manualResult struct {
	rows []searchResult
	done bool
	err  error
}

func (m manualResult) status() string {
	switch {
	case !m.done && len(m.rows) == 0:
		return "正在查找可换片源…"
	case !m.done:
		return "可直接选择，正在查找更多片源…"
	case m.err != nil && len(m.rows) > 0:
		return "部分片源未返回，可重新查找。"
	case m.err != nil:
		return "查找片源失败，请重试。"
	case len(m.rows) == 0:
		return "暂无包含当前分集的其他片源"
	}
	return ""
}

// The picker can close independently of playback. Guard queued UI updates
// with its own context even after the network request has finished.
func (r *androidRecoverySession) lookupManual(item searchResult, index int, refresh bool, publish func(manualResult)) context.CancelFunc {
	ctx, cancel := context.WithCancel(r.page)
	generation, client, special := r.generation, r.client, r.special
	valid := func() bool {
		return ctx.Err() == nil && r.valid(generation) && r.allowed() && client.inPlaybackScope(item.Source, special)
	}
	if !valid() {
		publish(manualResult{done: true, err: context.Canceled})
		cancel()
		return cancel
	}
	matches := func(items []searchResult) []searchResult {
		rows := androidManualSources(item, index, items)
		rows = slices.DeleteFunc(rows, func(v searchResult) bool { return !client.inPlaybackScope(v.Source, special) })
		client.speeds.rank(rows)
		return rows
	}
	shown := matches(r.rows)
	last := client.lastManual
	if !special && item.ID != "" && item.Source == last.source && item.ID == last.id && recent(time.Now(), last.at, time.Minute) {
		cached := matches(last.rows)
		shown = mergeSearchResults(shown, cached)
		if !refresh && len(cached) > 0 && len(cached) == len(last.rows) {
			r.rows = mergeSearchResults(r.rows, cached)
			publish(manualResult{rows: shown, done: true})
			cancel()
			return cancel
		}
	}
	publish(manualResult{rows: shown})
	var fresh []searchResult
	go func() {
		work, stop := context.WithTimeout(ctx, 15*time.Second)
		defer stop()
		accept := func(batch []searchResult) {
			r.post(func() {
				if !valid() {
					return
				}
				items := matches(batch)
				if len(items) == 0 {
					return
				}
				// Keep existing buttons in place while the user is choosing.
				fresh = mergeSearchResults(fresh, items)
				shown = mergeSearchResults(shown, items)
				r.rows = mergeSearchResults(r.rows, items)
				publish(manualResult{rows: shown})
			})
		}
		// TVBox search may only return a title and ID. Check the episode
		// list before showing a choice, without resolving any media URLs.
		const maxChecks = 8
		queue := make(chan searchResult, maxChecks)
		var workers sync.WaitGroup
		for range androidDetailConcurrency {
			workers.Go(func() {
				for v := range queue {
					if work.Err() != nil {
						return
					}
					if !client.inPlaybackScope(v.Source, special) {
						continue
					}
					check, done := context.WithTimeout(work, 5*time.Second)
					d, e := client.playableDetail(check, v.Source, v.ID, refresh, index)
					done()
					if e != nil || work.Err() != nil || (d.Source != "" && d.Source != v.Source) || (d.ID != "" && d.ID != v.ID) {
						continue
					}
					d = fillIdentity(d, v)
					if compatibleTitle(v, d) && sameAndroidTitle(item, d) && sameEpisode(item, d, index) && hasPlaybackEpisode(d, index) {
						accept([]searchResult{d})
					}
				}
			})
		}
		seen := make(map[string]bool)
		err := client.streamScopedOptions(work, item.Title, special, false, refresh, func(batch []searchResult) {
			accept(batch)
			for _, v := range androidSourceCandidates(item, index, batch) {
				if len(seen) >= maxChecks || work.Err() != nil {
					break
				}
				key := detailPath(v.Source, v.ID)
				if seen[key] || len(v.Episodes) > 0 || !client.inPlaybackScope(v.Source, special) {
					continue
				}
				seen[key] = true
				queue <- v
			}
		})
		close(queue)
		workers.Wait()
		r.post(func() {
			defer cancel()
			if !valid() {
				return
			}
			if err == nil && !special {
				client.lastManual = manualSnapshot{item.Source, item.ID, time.Now(), fresh}
			}
			if refresh && err == nil {
				// A successful explicit refresh supersedes previously found sources.
				shown = fresh
			}
			publish(manualResult{rows: shown, done: true, err: err})
		})
	}()
	return cancel
}
