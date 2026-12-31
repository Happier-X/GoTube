package main

import (
	"context"
	"errors"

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
	preferred    string
	state        tvbox.State
	original     vodHit
	requested    tvbox.Episode
	movie        bool
	auto, search bool
	hits         []vodHit
	lines        []vodLine
	resolver     *vodResolver
	seen         map[string]bool
	current      vodLine
	share        driveShare
	attempts     int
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

func newVODRecovery(st tvbox.State, film *vodFilm, flag string, ep tvbox.Episode, auto bool) *vodRecovery {
	primary := vodLine{film.hit.source, film.detail.Vod.ID, flag, ep}
	r := &vodRecovery{state: st, original: film.hit, auto: auto, lines: []vodLine{primary}, seen: map[string]bool{}}
	if !auto || ep.GeneratedName {
		return r
	}
	for _, route := range film.detail.Routes {
		if route.Flag != flag {
			continue
		}
		if matched, ok := matchingVODEpisode(ep, route, false); ok && matched.URL == ep.URL {
			r.requested = ep
			_, _, _, series := film.lookupTitle()
			r.movie = !series && len(route.Episodes) == 1
			r.addRoutes(film, flag)
			if identifiable(film.hit.item) && film.hit.source.page.site.Changeable != 0 {
				r.hits = film.alternatives
				r.search = film.alternatives == nil
			}
			break
		}
	}
	return r
}

func (r *vodRecovery) addRoutes(film *vodFilm, skip string) {
	routes := film.detail.Routes
	if len(routes) == 0 {
		return
	}
	first := tvbox.PickDefaultRoute(routes, "")
	transcode := preferredTranscode(routes, skip, r.requested, r.movie)
	add := func(route tvbox.PlayRoute) {
		if route.Flag != skip {
			if ep, ok := matchingVODEpisode(r.requested, route, r.movie); ok {
				r.lines = append(r.lines, vodLine{film.hit.source, film.detail.Vod.ID, route.Flag, ep})
			}
		}
	}
	if transcode >= 0 {
		add(routes[transcode])
	}
	// A regular source may have only transcode backups. Restrict group matching
	// to original-quality failures, where a different drive is not a counterpart.
	original := tvOriginalRoute.MatchString(skip) && !tvTranscodeRoute(skip)
	if !original || !tvTranscodeRoute(routes[first].Flag) {
		add(routes[first])
	}
	for i, route := range routes[:min(16, len(routes))] {
		if i != first && (!original || !tvTranscodeRoute(route.Flag)) {
			add(route)
		}
	}
}

func (r *vodRecovery) otherSource(ctx context.Context, p vodProfile) bool {
	if r.search {
		r.search = false
		result, err := p.search(ctx, r.state, r.original.item.Title)
		if err != nil {
			return false
		}
		for _, g := range result.groups {
			r.hits = append(r.hits, result.hits(g)...)
		}
	}
	for len(r.hits) > 0 && ctx.Err() == nil && r.attempts < 8 {
		h := r.hits[0]
		r.hits = r.hits[1:]
		a, b := r.original.source, h.source
		sameSite := a.sel.sub.ID == b.sel.sub.ID && a.page.site.Key == b.page.site.Key
		if sameSite || b.page.site.Changeable == 0 || !compatibleTitle(r.original.item, h.item) {
			continue
		}
		r.attempts++
		request, cancel := context.WithTimeout(ctx, androidSourceTimeout)
		film, err := p.film(request, h)
		cancel()
		if err != nil || !sameAndroidTitle(r.original.item, film.hit.item) {
			continue
		}
		r.addRoutes(film, "")
		if len(r.lines) > 0 {
			return true
		}
	}
	return false
}

func (r *vodRecovery) next(ctx context.Context, p vodProfile, base string) (*libraryPlayback, error) {
	var last error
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
