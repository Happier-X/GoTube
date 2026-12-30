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

// One transition from a playing episode. Keep only identity, never a media
// URL or plugin token. Recovery must revalidate details against the new plan.
type manualSwitch struct {
	target, id string
	index      int
	at         time.Time
	previous   searchResult
}

func (c *apiClient) rememberSwitch(from, to searchResult, index int) {
	c.pendingSwitch = nil
	target := sourceEpisodeIndex(from, to, index)
	if from.short || from.live || from.Source == to.Source || !sameAndroidTitle(from, to) ||
		target < 0 || !c.inPlaybackScope(from.Source, false) || !c.inPlaybackScope(to.Source, false) {
		return
	}
	c.pendingSwitch = &manualSwitch{
		target: to.Source, id: to.ID, index: target, at: time.Now(),
		previous: searchResult{Source: from.Source, ID: from.ID, SourceName: from.SourceName, Title: from.Title, Year: from.Year, DoubanID: from.DoubanID},
	}
}

// Keep one same-episode identity from the already loaded account history.
// It still needs a fresh detail check before the picker can offer it.
func (c *apiClient) rememberHistoryLine(entry libraryEntry, history []libraryEntry) {
	c.historyLine = nil
	if entry.Index < 1 || entry.IsShort || !c.inPlaybackScope(entry.Source, false) {
		return
	}
	if entry.group != nil {
		history = entry.olderSources()
	}
	target := searchResult{Title: entry.Title, Year: entry.Year}
	for _, v := range history {
		if v.Source == entry.Source || v.Index != entry.Index || v.PlayTime <= 0 || v.ID == "" ||
			v.Origin == "live" || v.IsShort || !c.inPlaybackScope(v.Source, false) {
			continue
		}
		row := searchResult{Source: v.Source, ID: v.ID, SourceName: v.SourceName, Title: v.Title, Year: v.Year}
		if sameAndroidTitle(target, row) {
			c.historyLine = &manualSwitch{target: entry.Source, id: entry.ID, index: entry.Index - 1, at: time.Now(), previous: row}
			return
		}
	}
}

func (r *androidRecoverySession) takePreviousSource(manual bool) {
	h := r.client.historyLine
	r.client.historyLine = nil
	if !manual && !r.special && h != nil && h.target == r.original.Source && h.id == r.original.ID &&
		h.index == r.index && recent(time.Now(), h.at, 10*time.Second) && sameAndroidTitle(h.previous, r.original) &&
		r.client.inPlaybackScope(h.previous.Source, false) {
		r.lastPlaying = &h.previous
	}
	s := r.client.pendingSwitch
	r.client.pendingSwitch = nil
	if !manual || s == nil || r.disableAuto || r.special || r.original.short || r.watch != nil ||
		!recent(time.Now(), s.at, 10*time.Second) || s.target != r.original.Source || s.id != r.original.ID ||
		s.index != r.index || !sameAndroidTitle(s.previous, r.original) || !r.client.inPlaybackScope(s.previous.Source, false) {
		return
	}
	r.previousSource = &s.previous
	// Once playback starts we stop automatic rollback. The picker can
	// still recheck this identity when the new source's search is sparse.
	r.lastPlaying = &s.previous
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
	var prior *searchResult
	if v := r.lastPlaying; !special && v != nil && v.Source != item.Source && v.ID != "" &&
		index == r.index && sameAndroidTitle(*v, item) && client.inPlaybackScope(v.Source, false) {
		prior = v
	}
	last := client.lastManual
	if !special && item.ID != "" && item.Source == last.source && item.ID == last.id && recent(time.Now(), last.at, time.Minute) {
		cached := matches(last.rows)
		shown = mergeSearchResults(shown, cached)
		// A previous line already verified for this episode need not force
		// another full search. Selecting it still resolves playback afresh.
		if !refresh && len(cached) > 0 && len(cached) == len(last.rows) && (prior == nil ||
			slices.ContainsFunc(cached, func(v searchResult) bool {
				return v.Source == prior.Source && v.ID == prior.ID && sameAndroidTitle(v, *prior)
			})) {
			r.rows = mergeSearchResults(r.rows, cached)
			publish(manualResult{rows: shown, done: true})
			cancel()
			return cancel
		}
	}
	publish(manualResult{rows: shown})
	retryEmpty := len(shown) == 0
	var fresh []searchResult
	go func() {
		const attempt = 15 * time.Second
		work, stop := context.WithTimeout(ctx, 2*attempt)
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
					d, e := client.playableDetail(check, v.Source, v.ID, refresh, sourceLookupIndex(item, v, index))
					done()
					if e != nil || work.Err() != nil || (d.Source != "" && d.Source != v.Source) || (d.ID != "" && d.ID != v.ID) {
						continue
					}
					d = fillIdentity(d, v)
					if compatibleTitle(v, d) && sameAndroidTitle(item, d) && hasPlaybackEpisode(d, sourceEpisodeIndex(item, d, index)) {
						accept([]searchResult{d})
					}
				}
			})
		}
		seen := make(map[string]bool)
		if prior != nil {
			seen[detailPath(prior.Source, prior.ID)] = true
			queue <- *prior
		}
		err := client.streamAlternates(work, item, index, special, refresh, retryEmpty, attempt, func(batch []searchResult) {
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
				// Remove stale choices from the session too, or reopening the
				// picker will merge them back into the refreshed list.
				replaced := make(map[string]bool, len(shown))
				for _, v := range shown {
					replaced[detailPath(v.Source, v.ID)] = true
				}
				kept := slices.DeleteFunc(slices.Clone(r.rows), func(v searchResult) bool {
					return replaced[detailPath(v.Source, v.ID)]
				})
				r.rows = mergeSearchResults(kept, fresh)
				shown = fresh
			}
			publish(manualResult{rows: shown, done: true, err: err})
		})
	}()
	return cancel
}
