package main

import (
	"strings"
	"time"
)

type episodeStamp struct {
	Index    int
	SaveTime int64
}
type seriesKey struct{ title, year string }
type historyProgress struct {
	exact  map[string]episodeStamp
	series map[seriesKey]libraryEntry
	at     time.Time
}

// Input is a single account and scope, sorted newest first. Keep the exact
// record for shorts and unknown years, which cannot safely switch providers.
func indexProgress(rows []libraryEntry) *historyProgress {
	h := &historyProgress{map[string]episodeStamp{}, map[seriesKey]libraryEntry{}, time.Now()}
	for _, e := range rows {
		if e.Index < 1 || e.Origin == "live" {
			continue
		}
		h.exact[e.Source+"+"+e.ID] = episodeStamp{e.watchEpisodeNumber(), e.SaveTime}
		if e.shiftedSlot || !e.seriesHistory() || !knownYear(e.Year) || e.SaveTime <= 0 || bonusEpisode(e.EpisodeLabel) {
			continue
		}
		key := seriesKey{watchTitleKey(e.Title), strings.TrimSpace(e.Year)}
		if _, ok := h.series[key]; !ok {
			h.series[key] = e
		}
	}
	return h
}

func (h *historyProgress) favoriteIndex(e libraryEntry) int {
	if h == nil {
		return 0
	}
	exact := h.exact[e.Source+"+"+e.ID]
	if e.seriesHistory() && knownYear(e.Year) {
		latest := h.series[seriesKey{watchTitleKey(e.Title), strings.TrimSpace(e.Year)}]
		if latest.SaveTime > exact.SaveTime && (e.TotalEpisodes <= 0 || latest.watchEpisodeNumber() <= e.TotalEpisodes) {
			return latest.watchEpisodeNumber()
		}
	}
	if exact.Index > e.TotalEpisodes && e.TotalEpisodes > 0 {
		return 0
	}
	return exact.Index
}

// A hint may move the seek within the requested source, never switch the
// source or persist another provider's checkpoint under this one's ID.
func (c *apiClient) sharedResume(history *episodeHistory, d *searchResult, current libraryEntry) libraryEntry {
	if d == nil || d.short || d.live || !knownYear(d.Year) || !c.inPlaybackScope(d.Source, false) {
		return current
	}
	c.historyMu.Lock()
	h := c.historyProgress
	c.historyMu.Unlock()
	if h == nil || !recent(time.Now(), h.at, 2*time.Minute) {
		return current
	}
	e := h.series[seriesKey{watchTitleKey(d.Title), strings.TrimSpace(d.Year)}]
	if e.SaveTime <= current.SaveTime || e.Index < 1 || !c.inPlaybackScope(e.Source, false) ||
		(e.Source == d.Source && e.ID == d.ID) {
		return current
	}
	label, ok := history.cloudLabel(d, e.Source, e.ID, e)
	if !ok {
		return current
	}
	e.EpisodeLabel = label
	number := numberedEpisode(label)
	if completeEpisodeLabels(d) && number != "" {
		var slots historyEpisodeSlots
		target := slots.match(d, number)
		if target < 0 {
			return current
		}
		e.Index = target + 1
		e.TotalEpisodes = len(d.Episodes)
	} else if len(d.Episodes) > 0 && (e.Index > len(d.Episodes) || !matchesProgressSlot(*d, number, e.Index-1)) {
		return current
	}
	if supplementalEpisode(d, e.Index-1) {
		return current
	}
	return e
}

// Capture only the latest checkpoint for each source on the UI thread.
// Workers must not read the mutable episode map while playback is saving.
type overlayRow struct {
	index int
	ep    episodeCheckpoint
}
type historyOverlay map[string]overlayRow

func (h *episodeHistory) historyOverlay() historyOverlay {
	if h == nil {
		return nil
	}
	out := historyOverlay{}
	for _, episodes := range h.shows {
		for i, ep := range episodes {
			if ep.Owner == "" || ep.SavedMS <= 0 {
				continue
			}
			old := out[ep.Owner].ep
			if ep.SavedMS > old.SavedMS || ep.SavedMS == old.SavedMS && ep.Revision > old.Revision {
				out[ep.Owner] = overlayRow{ep.providerSlot(i) + 1, ep}
			}
		}
	}
	for key, v := range out {
		if !v.ep.Pending && v.ep.Number == "" && v.ep.ExtrasBefore == 0 {
			delete(out, key)
		}
	}
	return out
}

// Merge into a private, already scoped history response before grouping.
// Only an in-memory or authenticated card can add an absent entry.
func (p historyOverlay) merge(c *apiClient, rows []libraryEntry) []libraryEntry {
	if len(p) == 0 {
		return rows
	}
	seen := map[string]bool{}
	changed := false
	for i := range rows {
		e := &rows[i]
		key := phoneKey(e.Source + "+" + e.ID)
		v, ok := p[key]
		if !ok {
			continue
		}
		seen[key] = true
		if v.ep.SavedMS < e.SaveTime || e.Origin == "live" || !c.inPlaybackScope(e.Source, false) {
			continue
		}
		if v.ep.Series != "" && knownYear(e.Year) && e.Title != "" && v.ep.Series != phoneKey("series", watchTitleKey(e.Title), strings.TrimSpace(e.Year)) {
			continue
		}
		if v.ep.SavedMS == e.SaveTime {
			if e.EpisodeLabel == "" && e.Index == v.index {
				e.EpisodeLabel = v.ep.Number
				e.shiftedSlot = v.ep.ExtrasBefore > 0
			}
			continue
		}
		if !v.ep.Pending {
			continue
		}
		if v.ep.preview != nil {
			if e.IsShort != v.ep.preview.IsShort {
				continue
			}
			cover := e.Cover
			e.playRecord = v.ep.preview.playRecord
			if e.Cover == "" {
				e.Cover = cover
			}
		} else {
			e.Index, e.SaveTime, e.EpisodeLabel = v.index, v.ep.SavedMS, v.ep.Number
			e.PlayTime, e.TotalTime = float64(v.ep.Seconds), v.ep.Duration
			if v.ep.Finished {
				e.PlayTime = e.TotalTime
			}
		}
		e.shiftedSlot = v.ep.ExtrasBefore > 0
		changed = true
	}
	for k, v := range p {
		e := v.ep.preview
		if !seen[k] && e != nil && c.inPlaybackScope(e.Source, false) {
			row := *e
			row.shiftedSlot = v.ep.ExtrasBefore > 0
			rows = append(rows, row)
			changed = true
		}
	}
	if changed {
		sortHistory(rows)
	}
	return rows
}
