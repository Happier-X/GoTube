// Adapted from MyDouyin ce63a428cf4f app/tv_player.go (Apache-2.0). See internal/mytv/NOTICE.
package main

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

var errVODExhausted = errors.New("没有其他可用的同集片源，请返回选集或手动切换站点")

type vodLine struct {
	source         vodSource
	detailID, flag string
	ep             tvbox.Episode
}

// One session per explicit episode selection. Only one request owns it at a
// time. Don't persist signed URLs, parser responses or temporary relay URLs.
type vodRecovery struct {
	lowering       bool // try verified lower qualities before a paired transcode
	refreshes      []time.Time
	refreshQuality string
	refreshCurrent bool
	preferred      string
	state          tvbox.State
	original       vodHit
	requested      tvbox.Episode
	movie          bool
	auto, search   bool
	hits           []vodHit
	lines          []vodLine
	resolver       *vodResolver
	seen           map[string]bool
	current        vodLine
	share          driveShare
	attempts       int
}

func (r *vodRecovery) retryInterruption(reason string, now time.Time) bool {
	switch {
	case strings.Contains(reason, "解码器"):
		return false
	case reason == noMediaData:
		// An unchanged buffer gets one fresh URL before trying other lines.
		return r.scheduleRefresh(now, 1)
	default:
		return r.refreshAfterDrop(now)
	}
}

// Bound retries by line, not by the signed URL which changes on every refresh.
func (r *vodRecovery) refreshAfterDrop(now time.Time) bool {
	return r.scheduleRefresh(now, 3)
}

func (r *vodRecovery) scheduleRefresh(now time.Time, budget int) bool {
	if r.refreshCurrent || r.resolver == nil {
		return false
	}
	if quality := r.resolver.qualityLabel(); quality != r.refreshQuality {
		r.refreshes = nil
		r.refreshQuality = quality
	}
	for len(r.refreshes) > 0 && now.Sub(r.refreshes[0]) >= 2*time.Minute {
		r.refreshes = r.refreshes[1:]
	}
	if len(r.refreshes) >= budget {
		return false
	}
	r.refreshes = append(r.refreshes, now)
	r.refreshCurrent = true
	return true
}

func (r *vodRecovery) reopen(ctx context.Context, p vodProfile, base string) (*libraryPlayback, error) {
	line := r.current
	request, cancel := context.WithTimeout(ctx, androidSourceTimeout)
	defer cancel()
	fresh, err := p.episodeResolver(request, line.source.sel.cfg, line.source.page, line.detailID, line.flag, line.ep)
	if err != nil {
		return nil, err
	}
	fresh.preferred = r.resolver.qualityLabel()
	// Permit the same URL on a reconnect without resetting cross-line history.
	seen := map[string]bool{}
	v, err := fresh.next(request, p, base, seen)
	if err != nil {
		return nil, err
	}
	for k := range seen {
		r.seen[k] = true
	}
	r.resolver = fresh
	return v, nil
}

func vodLabel(ep tvbox.Episode) string {
	if ep.GeneratedName {
		return ""
	}
	return episodeKey(searchResult{routeEpisode: ep.Name}, 0)
}
func uniqueVODEpisode(route tvbox.PlayRoute, key string) (tvbox.Episode, bool) {
	var match tvbox.Episode
	if key == "" {
		return match, false
	}
	for _, ep := range route.Episodes {
		if vodLabel(ep) != key {
			continue
		}
		if match.URL != "" {
			return tvbox.Episode{}, false
		}
		match = ep
	}
	return match, match.URL != ""
}

func newVODPrimary(film *vodFilm, flag string, ep tvbox.Episode) *vodRecovery {
	primary := vodLine{film.hit.source, film.detail.Vod.ID, flag, ep}
	return &vodRecovery{original: film.hit, lines: []vodLine{primary}, seen: map[string]bool{}}
}

func newVODRecovery(st tvbox.State, film *vodFilm, flag string, ep tvbox.Episode, auto bool) *vodRecovery {
	r := newVODPrimary(film, flag, ep)
	r.state, r.auto = st, auto
	if ep.GeneratedName || !auto && !tvOriginalQuality(flag) {
		return r
	}
	for i, route := range film.detail.Routes {
		if route.Flag != flag {
			continue
		}
		if matched, ok := matchingVODEpisode(ep, route, false); ok && matched.URL == ep.URL {
			r.requested = ep
			_, _, _, series := film.lookupTitle()
			r.movie = !series && len(route.Episodes) == 1
			r.addRoutes(film, i)
			if auto && identifiable(film.hit.item) && film.hit.source.page.site.Changeable != 0 {
				r.queueSources(film.alternatives)
				r.search = film.alternatives == nil
			}
			break
		}
	}
	return r
}

// A paired transcode belongs to the original-quality attempt even when
// automatic switching is off. Continue rotation from the last attempted line.
func (r *vodRecovery) addRoutes(film *vodFilm, current int) {
	routes := film.detail.Routes
	if len(routes) == 0 {
		return
	}
	// Anchor every match to the selection. An intermediate seasonless label
	// must not allow a later jump to another season.
	matches := make([]tvbox.Episode, len(routes))
	seen := make(map[[2]string]bool)
	if current >= 0 {
		seen[[2]string{routes[current].Flag, r.requested.URL}] = true
	}
	for i, route := range routes {
		if i == current || !r.auto && !tvTranscodeRoute(route.Flag) {
			continue
		}
		if ep, ok := matchingVODEpisode(r.requested, route, r.movie); ok {
			key := [2]string{route.Flag, ep.URL}
			if !seen[key] {
				seen[key], matches[i] = true, ep
			}
		}
	}
	add := func(i int) {
		r.lines = append(r.lines, vodLine{film.hit.source, film.detail.Vod.ID, routes[i].Flag, matches[i]})
		matches[i] = tvbox.Episode{}
		current = i
	}
	if current < 0 { // Newly opened backup site.
		current = tvbox.PickDefaultRoute(routes, "")
		if matches[current].URL != "" {
			add(current)
		}
	}
	for {
		next := preferredTranscode(routes, routes[current].Flag, matches)
		if next < 0 && r.auto {
			for off := 1; off < len(routes); off++ {
				i := (current + off) % len(routes)
				if matches[i].URL != "" && !tvTranscodeRoute(routes[i].Flag) {
					next = i
					break
				}
			}
		}
		if next < 0 {
			return
		}
		add(next)
	}
}

const vodRecoverySiteLimit = 4 // includes the selected site

func (r *vodRecovery) queueSources(hits []vodHit) {
	key := func(h vodHit) [2]string { return [2]string{h.source.sel.sub.ID, h.source.page.site.Key} }
	original := key(r.original)
	start := 0
	for i, h := range hits {
		if key(h) == original && h.item.ID == r.original.item.ID {
			start = i + 1
			break
		}
	}
	seen := map[[2]string]bool{original: true}
	for off := 0; off < len(hits) && len(seen) < vodRecoverySiteLimit; off++ {
		h := hits[(start+off)%len(hits)]
		k := key(h)
		if seen[k] || h.source.page.site.Changeable == 0 || !compatibleTitle(r.original.item, h.item) {
			continue
		}
		seen[k] = true
		r.hits = append(r.hits, h)
	}
}

func (r *vodRecovery) otherSource(ctx context.Context, p vodProfile) bool {
	if r.search {
		r.search = false
		result, err := p.search(ctx, r.original.searchState(r.state), r.original.item.Title)
		if err != nil {
			return false
		}
		var hits []vodHit
		for _, g := range result.groups {
			hits = append(hits, result.hits(g)...)
		}
		r.queueSources(hits)
	}
	for len(r.hits) > 0 && ctx.Err() == nil {
		h := r.hits[0]
		r.hits = r.hits[1:]
		r.attempts++
		request, cancel := context.WithTimeout(ctx, androidSourceTimeout)
		film, err := p.film(request, h)
		cancel()
		if err != nil || !sameAndroidTitle(r.original.item, film.hit.item) {
			continue
		}
		r.addRoutes(film, -1)
		if len(r.lines) > 0 {
			return true
		}
	}
	return false
}

func (r *vodRecovery) next(ctx context.Context, p vodProfile, base string) (*libraryPlayback, error) {
	lowering := r.lowering
	r.lowering = false
	if r.refreshCurrent {
		r.refreshCurrent = false
		v, err := r.reopen(ctx, p, base)
		if err == nil || errors.Is(err, errVODPlugin) || errors.Is(err, errVODChanged) || errors.Is(err, spiderIssue("digest")) {
			return v, err
		}
	}
	var last error
	// After a player failure prefer the matching transcode over another
	// quality from the failed original. A resolver still exhausts its own
	// parsers normally when no playable URL was returned in the first place.
	if !lowering && r.resolver != nil && len(r.lines) > 0 && tvTranscodeRoute(r.lines[0].flag) && tvOriginalQuality(r.current.flag) {
		r.resolver = nil
	}
	for ctx.Err() == nil {
		if r.resolver == nil {
			if len(r.lines) == 0 && !r.otherSource(ctx, p) {
				break
			}
			line := r.lines[0]
			r.lines = r.lines[1:]
			if r.share.link == "" {
				raw, _ := splitInlineHeaders(line.ep.URL)
				r.share, _ = parseDriveShare(raw)
			}
			request, cancel := context.WithTimeout(ctx, androidSourceTimeout)
			r.resolver, last = p.episodeResolver(request, line.source.sel.cfg, line.source.page, line.detailID, line.flag, line.ep)
			cancel()
			if last != nil {
				if errors.Is(last, errVODPlugin) || errors.Is(last, errVODChanged) || errors.Is(last, spiderIssue("digest")) {
					return nil, last
				}
				continue
			}
			r.current = line
			r.refreshes = nil
			r.resolver.preferred = r.preferred
		}
		video, err := r.resolver.next(ctx, p, base, r.seen)
		if r.share.link == "" {
			r.share = r.resolver.share
		}
		if err == nil {
			return video, nil
		}
		if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == context.DeadlineExceeded {
			break
		}
		if !errors.Is(err, errVODParse) {
			return nil, err
		}
		last = err
		r.resolver = nil
	}
	// A slow backup should not hide an already identified share. Explicit
	// cancellation, including leaving the page, must dismiss it.
	if r.share.link != "" && ctx.Err() != context.Canceled {
		return nil, r.share
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if last != nil && len(r.seen) == 0 {
		return nil, last
	}
	return nil, errVODExhausted
}
