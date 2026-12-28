package main

import (
	"context"
	"errors"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const planBlock = 16
const planPage = 256

var errPlanBlocks = errors.New("片源增量数据不完整")

// On a cold sync, overlap two fixed-size pages. Keep delta requests
// sequential so an unchanged page never triggers a speculative download.
func (c *apiClient) appendPlanPages(ctx context.Context, path string, plan, old *cmsPlan) error {
	offset := len(plan.Sources)
	total, revision := plan.Total, plan.Revision
	pair := old == nil && offset%planPage == 0 && total-offset > planPage
	read := func(ctx context.Context, start int) (cmsPlan, error) {
		page, err := requestJSON[cmsPlan](ctx, c, path+"&offset="+strconv.Itoa(start)+old.blockParams(start))
		if err != nil {
			return cmsPlan{}, err
		}
		if page.Version != 2 || page.Revision != revision || page.Total != total || page.Unchanged ||
			!page.restoreBlocks(old, start) || len(page.Sources) == 0 || len(page.Sources) > total-start ||
			(pair && len(page.Sources) != min(planPage, total-start)) {
			return cmsPlan{}, errors.New("片源列表已变化")
		}
		return page, nil
	}
	var pages [2]cmsPlan
	if !pair {
		page, err := read(ctx, offset)
		if err != nil {
			return err
		}
		pages[0] = page
	} else {
		work, cancel := context.WithCancel(ctx)
		defer cancel()
		type result struct {
			index int
			page  cmsPlan
			err   error
		}
		done := make(chan result, len(pages))
		for i := range pages {
			go func() {
				page, err := read(work, offset+i*planPage)
				done <- result{i, page, err}
			}()
		}
		for range pages {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case r := <-done:
				if r.err != nil {
					return r.err
				}
				pages[r.index] = r.page
			}
		}
	}
	for _, page := range pages {
		plan.Sources = append(plan.Sources, page.Sources...)
		plan.Blocks = append(plan.Blocks, page.Blocks...)
	}
	return nil
}

func (s cmsSite) sameConfiguration(other cmsSite) bool {
	if s.Name != other.Name || s.API != other.API || s.Weight != other.Weight || s.Key != other.Key {
		return false
	}
	if s.Plugin == other.Plugin {
		return true
	}
	return s.Plugin != nil && other.Plugin != nil && s.Plugin.pinSite == other.Plugin.pinSite && s.cacheIdentity() == other.cacheIdentity()
}

// Only carry over results after validating the entire new, authorized list.
// Never extend a result's TTL or revive a consumed first-play opportunity.
func (d *directCatalog) reconcilePlanLocked(old *cmsPlan, sites map[string]*cmsSite, now time.Time) {
	p := d.plan
	if old == nil || old.Version != 2 || p.Version != 2 || old.Revision == "" || p.Revision == "" ||
		old.Pages != p.Pages || !slices.Equal(old.Blocked, p.Blocked) {
		clear(d.cache)
		clear(d.cooldown)
		d.nextCMS, d.nextPlugin = searchCursor{}, searchCursor{}
		return
	}
	// Never remove changed sites from the new plan's lookup index.
	sites = maps.Clone(sites)
	for _, before := range old.Sources {
		after := sites[before.Key]
		if after == nil {
			continue
		}
		if !before.sameConfiguration(*after) {
			delete(sites, before.Key)
		}
	}
	for key, entry := range d.cache {
		if sites[entry.source] == nil || !now.Before(entry.until) {
			delete(d.cache, key)
		}
	}
	for key, until := range d.cooldown {
		if sites[key] == nil || !now.Before(until) {
			delete(d.cooldown, key)
		}
	}
	for _, cursor := range []*searchCursor{&d.nextCMS, &d.nextPlugin} {
		cursor.generation++
		for key := range cursor.visited {
			if sites[key] == nil {
				delete(cursor.visited, key)
			}
		}
	}
}

// Only reuse complete pages advertised by the current authorized snapshot.
// A changed page still uses the normal per-block delta request.
func (p *cmsPlan) reusePage(old *cmsPlan, offset int) bool {
	if old == nil || offset < planPage || offset%planPage != 0 || offset >= p.Total || offset >= len(old.Sources) {
		return false
	}
	end := offset + min(planPage, p.Total-offset)
	if end != min(offset+planPage, len(old.Sources)) {
		return false
	}
	startBlock, endBlock := offset/planBlock, (end+planBlock-1)/planBlock
	const first = planPage / planBlock
	if len(p.Blocks) != startBlock || endBlock > len(old.Blocks) || endBlock-first > len(p.TailBlocks) {
		return false
	}
	current := p.TailBlocks[startBlock-first : endBlock-first]
	if !slices.Equal(current, old.Blocks[startBlock:endBlock]) {
		return false
	}
	p.Sources = append(p.Sources, old.Sources[offset:end]...)
	p.Blocks = append(p.Blocks, current...)
	return true
}

func (p *cmsPlan) planCheckParams() string {
	if p == nil || p.Version != 2 || p.Revision == "" {
		return ""
	}
	return "&manifest=1&known=" + url.QueryEscape(p.Revision) + p.blockParams(0)
}

// Only the rows and hashes are reusable. Keep current policy and routing
// from the authenticated reply and validate every row again at install.
func (p *cmsPlan) restoreConfirmedDisk(old *cmsPlan) bool {
	if old == nil || !p.Unchanged || p.Version != 2 || p.Revision == "" || p.Revision != old.Revision || p.Total != len(old.Sources) {
		return false
	}
	p.Sources, p.Blocks = old.Sources, old.Blocks
	p.fromDisk = true
	p.Unchanged = false
	return true
}

func (p *cmsPlan) blockParams(offset int) string {
	if p == nil || offset%planPage != 0 || offset/planBlock >= len(p.Blocks) {
		return ""
	}
	start := offset / planBlock
	return "&blocks=" + url.QueryEscape(strings.Join(p.Blocks[start:min(start+planPage/planBlock, len(p.Blocks))], ","))
}

// Reassemble before validating/installing the entire plan. Never modify the
// old snapshot: playback may still be using it during this request.
func (p *cmsPlan) restoreBlocks(old *cmsPlan, offset int) bool {
	if len(p.Blocks) == 0 {
		return old.blockParams(offset) == "" || p.Total == 0 || p.Revision == "" || len(p.Sources) == min(planPage, p.Total-offset)
	}
	n := min(planPage, p.Total-offset)
	if n <= 0 || offset%planPage != 0 || len(p.Blocks) != (n+planBlock-1)/planBlock {
		return false
	}
	incoming := p.Sources
	rows := make([]cmsSite, 0, n)
	for i, hash := range p.Blocks {
		if !spiderDigest.MatchString(hash) {
			return false
		}
		start := offset + i*planBlock
		size := min(planBlock, n-i*planBlock)
		if old != nil && start/planBlock < len(old.Blocks) && old.Blocks[start/planBlock] == hash {
			if start+size > len(old.Sources) {
				return false
			}
			rows = append(rows, old.Sources[start:start+size]...)
		} else {
			if len(incoming) < size {
				return false
			}
			rows = append(rows, incoming[:size]...)
			incoming = incoming[size:]
		}
	}
	if len(incoming) != 0 {
		return false
	}
	p.Sources = rows
	return true
}
