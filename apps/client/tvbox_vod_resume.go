package main

import (
	"runtime"
	"slices"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// MyDouyin 224818d0 tv_player.go (ended, tvSeek) and app.go (seekRunsOut).
// Some decoders loop the final frames instead of emitting EOF.
func vodAtEnd(v platformVideoState) bool {
	return v.Ready && v.Playing && !v.Ended && v.Duration > 2*time.Second && v.Position >= v.Duration-300*time.Millisecond
}

func vodSeekTarget(v platformVideoState, to time.Duration, playing bool) (time.Duration, bool) {
	if playing && v.Duration > 2*time.Second && to > v.Position && to >= v.Duration-time.Second {
		return v.Duration, true
	}
	if v.Duration > time.Second {
		to = min(to, v.Duration-time.Second)
	}
	return max(0, to), false
}

// A cursor belongs to the selected film even when an automatic retry plays
// a different subscription. Only an exact episode match can move it to another route.
type vodCursor struct {
	film         *vodFilm
	route, index int
}

func (c vodCursor) line() tvbox.PlayRoute  { return c.film.detail.Routes[c.route] }
func (c vodCursor) episode() tvbox.Episode { return c.line().Episodes[c.index] }
func (c vodCursor) step(delta int) (vodCursor, bool) {
	c.index += delta
	return c, c.index >= 0 && c.index < len(c.line().Episodes)
}
func (c vodCursor) playing(line vodLine) vodCursor {
	if line.source.sel != c.film.hit.source.sel || line.source.page.site.Key != c.film.hit.source.page.site.Key || line.flag == c.line().Flag {
		return c
	}
	for i, r := range c.film.detail.Routes {
		if r.Flag != line.flag {
			continue
		}
		if j := slices.Index(r.Episodes, line.ep); j >= 0 {
			// A partial backup route must not strand the user on its last
			// item or make the next-episode button skip a missing episode.
			next, ok := c.step(1)
			if ok != (j+1 < len(r.Episodes)) || ok && (vodLabel(next.episode()) == "" || vodLabel(next.episode()) != vodLabel(r.Episodes[j+1])) {
				return c
			}
			return vodCursor{c.film, i, j}
		}
	}
	return c
}
func watchFinished(h tvbox.HistoryEntry) bool {
	return h.Finished || h.Duration > 0 && h.Position > 0 && h.Position >= h.Duration-time.Second
}

// An explicit episode label survives a reordered list or an expired signed URL.
// For generated or repeated labels use the exact original item only.
func restoreVOD(d *vodFilm, h tvbox.HistoryEntry) (vodCursor, bool) {
	if !matchesVODHistory(d.bookmark(), h) {
		return vodCursor{}, false
	}
	routes := d.detail.Routes
	preferred := tvbox.PickDefaultRoute(routes, h.RouteFlag)
	key := vodLabel(tvbox.Episode{Name: h.EpisodeName})
	for pass := 0; pass <= len(routes); pass++ {
		i := pass - 1
		if pass == 0 {
			i = preferred
		} else if i == preferred {
			continue
		}
		if i >= len(routes) {
			break
		}
		r := routes[i]
		if r.Flag == h.RouteFlag && h.EpisodeIdx < len(r.Episodes) {
			ep := r.Episodes[h.EpisodeIdx]
			if h.EpisodeKey == phoneKey(ep.Name, ep.URL) {
				return vodCursor{d, i, h.EpisodeIdx}, true
			}
		}
		if key == "" {
			continue
		}
		if ep, ok := uniqueVODEpisode(r, key); ok {
			return vodCursor{d, i, slices.Index(r.Episodes, ep)}, true
		}
		// An ambiguous original route cannot be disambiguated by a backup
		// that happens to list only one of the identically named episodes.
		if r.Flag == h.RouteFlag && slices.ContainsFunc(r.Episodes, func(ep tvbox.Episode) bool { return vodLabel(ep) == key }) {
			return vodCursor{}, false
		}
	}
	return vodCursor{}, false
}
func (c vodCursor) continuation(h tvbox.HistoryEntry) (vodCursor, time.Duration) {
	if watchFinished(h) {
		if next, ok := c.step(1); ok {
			return next, 0
		}
		return c, 0
	}
	return c, vodResumePosition(h, runtime.GOOS == "android")
}

func vodResumePosition(h tvbox.HistoryEntry, mobile bool) time.Duration {
	if mobile && h.Duration > 0 && h.Position >= h.Duration-15*time.Second {
		return 0
	}
	return max(0, h.Position)
}
func (c vodCursor) checkpoint(quality string) tvbox.HistoryEntry {
	ref := c.film.bookmark()
	ep := c.episode()
	h := tvbox.HistoryEntry{SubscriptionID: ref.SubscriptionID, Depot: ref.Depot, SiteKey: ref.SiteKey, SiteName: ref.SiteName, VodID: ref.VodID, Title: ref.Title, RouteFlag: watchText(c.line().Flag), EpisodeIdx: c.index, EpisodeKey: phoneKey(ep.Name, ep.URL), Quality: watchText(quality)}
	if key := vodLabel(ep); key != "" {
		name := watchText(ep.Name)
		if _, unique := uniqueVODEpisode(c.line(), key); unique && vodLabel(tvbox.Episode{Name: name}) == key {
			h.EpisodeName = name
		}
	}
	return h
}

type vodRecorder struct {
	store *tvbox.Store
	entry tvbox.HistoryEntry
	ended bool
}

// Some backends publish completion both on playback end and on disposal.
func (r *vodRecorder) advance(v videoState, auto, hasNext bool) bool {
	if !v.Ready || v.Live {
		return false
	}
	first := v.Ended && !r.ended
	r.ended = v.Ended
	return first && auto && hasNext
}

// Save at the upstream five-second cadence and on seek, pause, completion
// and player cleanup. The last cleanup event may repeat the same checkpoint.
func (r *vodRecorder) record(v videoState, now time.Time) bool {
	h := &r.entry
	if r.store == nil || h.VodID == "" || !v.Ready || v.Live || v.PositionMS < 0 {
		return false
	}
	// A player disposed before its first seek must not clear an existing
	// resume point. Still honor a seek to zero after playback has started.
	if !v.Ended && v.PositionMS == 0 && (!v.Checkpoint || h.UpdatedAt.IsZero() || h.Finished) {
		return false
	}
	if !v.Ended && !h.Finished && !v.Checkpoint && !h.UpdatedAt.IsZero() && now.Sub(h.UpdatedAt) < 5*time.Second {
		return false
	}
	pos, dur := time.Duration(v.PositionMS)*time.Millisecond, time.Duration(v.DurationMS)*time.Millisecond
	if v.Ended && dur <= 0 {
		// Some players clear both counters before publishing the end event.
		dur = h.Duration
		pos = max(pos, h.Position)
	}
	if dur > 0 && (v.Ended || pos > dur) {
		pos = dur
	}
	if !h.UpdatedAt.IsZero() && pos == h.Position && dur == h.Duration && h.Finished == v.Ended {
		return false
	}
	h.Position, h.Duration, h.Finished, h.UpdatedAt = pos, max(0, dur), v.Ended, now
	_ = r.store.SaveHistory(*h)
	return true
}

func (r *vodResolver) qualityLabel() string {
	for _, q := range r.choices {
		if q.URL == r.selected {
			return q.Name
		}
	}
	return ""
}

// Reorder only the retry queue. Keep menu order and all other qualities intact.
func (r *vodResolver) preferQuality() {
	if r.preferred == "" {
		return
	}
	match := -1
	for i, raw := range r.reply.urls {
		if r.reply.labels[raw] == r.preferred {
			if match >= 0 {
				return
			}
			match = i
		}
	}
	if match > 0 {
		raw := r.reply.urls[match]
		copy(r.reply.urls[1:match+1], r.reply.urls[:match])
		r.reply.urls[0] = raw
	}
}
