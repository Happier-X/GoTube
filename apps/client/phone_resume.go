package main

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type episodeStart struct {
	index   int
	seconds int64
	label   string
}

type episodeNavigation struct {
	descending bool
	extras     map[int]bool
}

func extraAt(d *searchResult, index int) bool {
	return len(d.Episodes) > 1 && !d.short && !d.live && d.Source != "directplay" && bonusEpisode(rawEpisode(d, index))
}

func preferResume(candidateExtra, currentExtra, newer bool) bool {
	if candidateExtra != currentExtra {
		return !candidateExtra
	}
	return newer
}

// A mixed playlist has just one shared history card. Opening a trailer
// manually must not replace the episode being watched on another device.
func supplementalEpisode(d *searchResult, index int) bool {
	if !extraAt(d, index) {
		return false
	}
	for i := range d.Episodes {
		if !extraAt(d, i) {
			return true
		}
	}
	return false
}

// Never remove entries from the picker or change the provider's indices.
// Infer descending order only from consecutive, explicitly numbered episodes.
func navigationFor(d *searchResult) episodeNavigation {
	var nav episodeNavigation
	n := len(d.Episodes)
	if n < 2 || d.short || d.live || d.Source == "directplay" {
		return nav
	}
	ordered := len(d.EpisodeTitles) == n
	prev, season := 0, ""
	for i, title := range d.EpisodeTitles {
		if i >= n {
			break
		}
		if bonusEpisode(title) {
			if nav.extras == nil {
				nav.extras = make(map[int]bool)
			}
			nav.extras[i] = true
			continue
		}
		if !ordered {
			continue
		}
		label := numberedEpisode(title)
		var current, digits string
		if m := episodeNumber.FindStringSubmatch(label); m != nil {
			digits = m[1]
		} else if m := seasonEpisode.FindStringSubmatch(label); m != nil {
			current, digits = m[1], m[2]
		}
		number := atoi(digits)
		if number < 1 || len(digits) > 5 || prev > 0 && (current != season || number != prev-1) {
			ordered = false
		}
		prev, season = number, current
	}
	nav.descending = ordered && n-len(nav.extras) >= 2
	return nav
}

// If the source or the user's filter leaves only extras, keep them playable.
func (nav episodeNavigation) skips(count int, hidden map[int]bool) map[int]bool {
	if len(nav.extras) == 0 || len(nav.extras) == count {
		return hidden
	}
	if len(hidden) == 0 {
		return nav.extras
	}
	for i := range count {
		if !hidden[i] && !nav.extras[i] {
			skip := maps.Clone(hidden)
			maps.Copy(skip, nav.extras)
			return skip
		}
	}
	return hidden
}

func nextInSeries(index, count int, hidden map[int]bool, descending bool) int {
	if !descending {
		return nextVisible(index, count, hidden)
	}
	if index < 0 {
		index = count
	}
	if next := previousVisible(index, hidden); next >= 0 {
		return next
	}
	return count
}

func previousVisible(current int, hidden map[int]bool) int {
	i := current - 1
	for i >= 0 && hidden[i] {
		i--
	}
	return i
}

func (entry libraryEntry) finished() bool {
	return entry.TotalTime > 0 && entry.PlayTime >= entry.TotalTime
}

// The history API numbers episodes from one. Keep all local navigation on
// original zero-based indices, regardless of sort order and hidden episodes.
func episodeStartFor(record libraryEntry, d *searchResult, hidden map[int]bool) episodeStart {
	count := len(d.Episodes)
	nav := navigationFor(d)
	hidden = nav.skips(count, hidden)
	first := nextInSeries(-1, count, hidden, nav.descending)
	if first >= count {
		return episodeStart{-1, 0, "暂无可播放分集"}
	}
	i := record.Index - 1
	if i < 0 || i >= count {
		return episodeStart{first, 0, "立即播放"}
	}
	if !hidden[i] && !record.finished() {
		return episodeStart{i, record.resumeSeconds(), "继续播放"}
	}
	if next := nextInSeries(i, count, hidden, nav.descending); next < count {
		return episodeStart{next, 0, nav.nextLabel(d, next)}
	}
	if !hidden[i] {
		return episodeStart{i, 0, "重新播放"}
	}
	return episodeStart{first, 0, "立即播放"}
}

func (nav episodeNavigation) nextLabel(d *searchResult, index int) string {
	raw := rawEpisode(d, index)
	if number := numberedEpisode(raw); number != "" {
		if n := atoi(number); n > 0 {
			return fmt.Sprintf("播放第 %d 集", n)
		}
		if len(raw) <= 64 {
			return "播放" + raw
		}
		return "播放" + number
	}
	if len(nav.extras) != 0 {
		return "播放下一集"
	}
	return fmt.Sprintf("播放第 %d 集", index+1)
}

func (a *app) phonePlayAction(detail *searchResult, view *phoneEpisodeView, resume *ui.Signal[libraryEntry]) {
	plan := ui.NewMemo(func() episodeStart { return episodeStartFor(resume.Get(), detail, view.hidden.Get()) })
	ui.PrimaryButton(func() string { return plan.Get().label }).Style(touchStyle).Disabled(func() bool { return plan.Get().index < 0 }).OnClick(func() {
		target := plan.Get()
		if target.index < 0 {
			return
		}
		if resume.Peek().Index > 0 && target.index != resume.Peek().Index-1 {
			target.seconds = view.resume(target.index)
		}
		a.openPlayback(*detail, target.index, target.seconds)
	})
}

func (entry libraryEntry) restartOrResume() int64 {
	if entry.finished() {
		return 0
	}
	return entry.resumeSeconds()
}

// Resolve the last watched episode by save time, not by the highest episode
// number or the furthest seek position. Rewatches can move in either direction.
func (h *episodeHistory) latest(detail *searchResult) (libraryEntry, episodeCheckpoint) {
	return h.findProgress(detail, nil)
}

type episodePosition struct {
	saved    int64
	revision uint64
	seconds  int64
}

func (h *episodeHistory) episodePositions(d *searchResult) map[int]episodePosition {
	positions := make(map[int]episodePosition)
	h.findProgress(d, positions)
	return positions
}

// Only relocate explicit numbers against a complete list. A repeated
// number has no unambiguous target. Keep season identifiers in the key.
type historyEpisodeSlots map[string]int

func (slots *historyEpisodeSlots) lookup(d *searchResult, target string) (int, bool) {
	if *slots == nil {
		*slots = make(historyEpisodeSlots)
		for i := range min(len(d.EpisodeTitles), len(d.Episodes)) {
			key := numberedEpisodeKey(d.EpisodeTitles[i])
			if key == "" {
				continue
			}
			if _, seen := (*slots)[key]; seen {
				(*slots)[key] = -1
			} else {
				(*slots)[key] = i
			}
		}
	}
	i, ok := (*slots)[target]
	return i, ok
}

func (slots *historyEpisodeSlots) match(d *searchResult, number string) int {
	if i, ok := slots.lookup(d, numberedEpisodeKey(number)); ok {
		return i
	}
	return -1
}

// A partial list cannot establish a new slot, but can disprove the old
// one. A repeated number is ambiguous even when the old slot still matches.
func (slots *historyEpisodeSlots) conflicts(d *searchResult, label string, index int) bool {
	if d.short || len(d.Episodes) < 2 || len(d.EpisodeTitles) == 0 {
		return false
	}
	// A labelled slot in a complete list is compared directly. Avoid
	// indexing the whole series again for each ordinary preload check.
	if completeEpisodeLabels(d) && rawEpisode(d, index) != "" {
		return false
	}
	key := numberedEpisodeKey(label)
	if key == "" {
		return false
	}
	i, found := slots.lookup(d, key)
	return found && i != index
}

func completeEpisodeLabels(d *searchResult) bool {
	return !d.short && len(d.Episodes) > 1 && len(d.EpisodeTitles) == len(d.Episodes)
}

// A route carries the requested episode. It cannot confirm what a newly
// fetched, partially labelled playlist actually contains at this slot.
func matchesProgressSlot(d searchResult, number string, index int) bool {
	var slots historyEpisodeSlots
	return slots.matchesProgressSlot(d, number, index)
}

func (slots *historyEpisodeSlots) matchesProgressSlot(d searchResult, number string, index int) bool {
	d.routeEpisode = ""
	return !slots.conflicts(&d, number, index) && sameEpisodeLabel(searchResult{routeEpisode: number}, d, index)
}

// Older clients stored a fingerprint of "第02集 夜晚" without a number.
// Recover only an exact provider label. The normal slot lookup still has
// to verify that this number occurs only once in the current list.
type legacyEpisodeLabels map[string]string

func (labels *legacyEpisodeLabels) number(d *searchResult, index int, ep episodeCheckpoint) (string, bool) {
	if ep.Number != "" || ep.Label == "" || !completeEpisodeLabels(d) {
		return ep.Number, true
	}
	if *labels == nil {
		*labels = make(legacyEpisodeLabels)
		for i, title := range d.EpisodeTitles {
			if number := historyEpisodeLabel(d, i); number != "" {
				key := phoneKey("episode", strings.ToUpper(titleKey(title)))
				(*labels)[key] = number
			}
		}
	}
	if n := (*labels)[ep.Label]; n != "" {
		return n, true
	}
	return "", historyEpisodeLabel(d, index) == "" || ep.Label == progressLabel(d, index)
}

func (h *episodeHistory) findProgress(detail *searchResult, positions map[int]episodePosition) (libraryEntry, episodeCheckpoint) {
	var latest episodeCheckpoint
	var result libraryEntry
	var latestExtra bool
	if h == nil || detail == nil || detail.live || detail.Source == "directplay" || detail.Source == "" || detail.ID == "" {
		return result, latest
	}
	owner := phoneKey(detail.Source + "+" + detail.ID)
	key := progressIdentity(detail)
	series := progressSeries(detail)
	count := len(detail.Episodes)
	var slots historyEpisodeSlots
	var legacy legacyEpisodeLabels
	numbered := completeEpisodeLabels(detail)
	var shiftedKey string
	var offsets []int
	offsetAt := func(index int) int {
		if len(detail.EpisodeTitles) == 0 || index <= 0 {
			return 0
		}
		if offsets == nil {
			offsets = make([]int, len(detail.EpisodeTitles)+1)
			for i, title := range detail.EpisodeTitles {
				offsets[i+1] = offsets[i]
				if title != "" && extraAt(detail, i) {
					offsets[i+1]++
				}
			}
		}
		return offsets[min(index, len(offsets)-1)]
	}
	consider := func(show string, index int, ep episodeCheckpoint) {
		if index < 0 {
			return
		}
		if count > 0 && index >= count && !numbered {
			return
		}
		sameKey := show == key
		if ep.ExtrasBefore > 0 && key != "" && ep.Owner == owner {
			if shiftedKey == "" {
				shiftedKey = phoneKey("offset", key, detail.Source, detail.ID)
			}
			sameKey = show == shiftedKey
		}
		if ep.Owner == owner {
			if count > 0 && !sameKey && (series == "" || series != ep.Series) {
				return
			}
		} else {
			// Never reuse a checkpoint on conflicting metadata, or assume
			// the same slot represents the same episode on a reordered line.
			if detail.short || count == 1 || count == 0 && ep.ExtrasBefore > 0 || (ep.Douban > 0 && detail.DoubanID > 0 && ep.Douban != detail.DoubanID) {
				return
			}
			if ep.Series != "" && series != "" && ep.Series != series {
				return
			}
			if series == "" || ep.Series != series {
				if key == "" || !sameKey || (detail.DoubanID <= 0 && !knownYear(detail.Year)) {
					return
				}
			}
		}
		number, ok := legacy.number(detail, index, ep)
		if !ok || count > 0 && index >= count && number == "" {
			return
		}
		ep.Number = number
		if numbered && ep.Number != "" {
			index = slots.match(detail, ep.Number)
			if index < 0 {
				return
			}
		} else if count > 0 && ep.Number != "" && !slots.matchesProgressSlot(*detail, ep.Number, index) {
			return
		} else if count > 0 && ep.Number == "" && (ep.Label == "" || rawEpisode(detail, index) == "") && ep.ExtrasBefore != offsetAt(index) {
			return
		} else if ep.Owner != owner {
			if ep.Label != progressLabel(detail, index) {
				return
			}
		}
		saved := ep.SavedMS
		if saved == 0 {
			saved = ep.Updated * 1000
		}
		if positions != nil {
			prev := positions[index]
			if saved > prev.saved || saved == prev.saved && ep.Revision > prev.revision {
				pos := episodePosition{saved: saved, revision: ep.Revision}
				if !ep.Finished && ep.Seconds > 1 {
					pos.seconds = ep.Seconds
				}
				positions[index] = pos
			}
		}
		// Retain old preview positions for the picker, but prefer an
		// existing main episode for automatic resume regardless of time.
		extra := extraAt(detail, index)
		newer := saved > result.SaveTime || saved == result.SaveTime && ep.Revision > latest.Revision
		if result.Index > 0 && !preferResume(extra, latestExtra, newer) {
			return
		}
		latestExtra = extra
		latest = ep
		result = libraryEntry{Source: detail.Source, ID: detail.ID,
			EpisodeLabel: ep.Number, Index: index + 1, TotalEpisodes: count, PlayTime: float64(ep.Seconds), TotalTime: ep.Duration, SaveTime: saved}
		if ep.Finished {
			result.PlayTime = ep.Duration
		}
	}
	for show, episodes := range h.shows {
		for index, ep := range episodes {
			consider(show, ep.providerSlot(index), ep)
		}
	}
	return result, latest
}

// When a site drops the label, use only the matching upload. Its provider
// slot is unsafe if an extra has been inserted or removed before it.
func (h *episodeHistory) cloudLabel(d *searchResult, source, id string, row libraryEntry) (string, bool) {
	if h == nil || row.EpisodeLabel != "" || row.SaveTime <= 0 {
		return row.EpisodeLabel, true
	}
	owner := phoneKey(source + "+" + id)
	index := row.Index - 1
	var legacy legacyEpisodeLabels
	for _, eps := range h.shows {
		for i, e := range eps {
			if e.SavedMS != row.SaveTime || e.Owner != owner || e.providerSlot(i) != index {
				continue
			}
			number, ok := legacy.number(d, index, e)
			if number == "" && (e.Label == "" || rawEpisode(d, index) == "") && e.ExtrasBefore != extrasBefore(d, index) {
				return "", false
			}
			return number, ok
		}
	}
	return "", true
}

// Re-read local progress on completion: the phone may have saved a newer
// checkpoint while the request was in flight.
func (h *episodeHistory) reconcile(detail *searchResult, cloud libraryEntry) libraryEntry {
	local, ep := h.latest(detail)
	if cloud.Index <= 0 {
		if local.Index > 0 && ep.SavedMS > 0 && !ep.Pending && ep.Owner == phoneKey(detail.Source+"+"+detail.ID) {
			// This source's confirmed record was deleted on another device.
			removal := h.prepareRemoval([]string{detail.Source + "+" + detail.ID})
			h.persist(removal.commit())
			local, _ = h.latest(detail)
		}
		return local
	}
	label, ok := h.cloudLabel(detail, detail.Source, detail.ID, cloud)
	if !ok {
		return local
	}
	cloud.EpisodeLabel = label
	if label := numberedEpisode(cloud.EpisodeLabel); label != "" {
		if completeEpisodeLabels(detail) {
			var slots historyEpisodeSlots
			target := slots.match(detail, label)
			if target < 0 {
				return local
			}
			cloud.Index = target + 1
			cloud.TotalEpisodes = len(detail.Episodes)
		} else if !matchesProgressSlot(*detail, label, cloud.Index-1) {
			return local
		}
	} else if label := strings.TrimSpace(cloud.EpisodeLabel); label != "" && completeEpisodeLabels(detail) {
		// A named preview or special must not fall back to a different
		// episode just because its former provider slot still exists.
		if current := rawEpisode(detail, cloud.Index-1); current != "" && current != label {
			return local
		}
	}
	if cloud.Index > len(detail.Episodes) {
		return local
	}
	if local.Index > 0 {
		localExtra, cloudExtra := extraAt(detail, local.Index-1), extraAt(detail, cloud.Index-1)
		if !preferResume(cloudExtra, localExtra, cloud.SaveTime > local.SaveTime) {
			return local
		}
	}
	if h != nil && cloud.SaveTime > 0 {
		h.persist(h.record(detail, cloud.playRecord, false))
	}
	return cloud
}

func (a *app) detailProgress(detail *searchResult, active func() bool) *ui.Signal[libraryEntry] {
	resume := ui.NewSignal(libraryEntry{})
	type resumeKey struct {
		active   bool
		revision int
	}
	ui.Watch(func() resumeKey { return resumeKey{active(), a.historyRevision.Get()} }, func(key, _ resumeKey) {
		if !key.active {
			return
		}
		revision := key.revision
		history := a.episodeHistory
		special := a.api.scope.special(detail.Source)
		if special {
			history = nil
		}
		local, ep := history.latest(detail)
		resume.Set(a.api.sharedResume(history, detail, local))
		if local.Index > 0 && !ep.Pending && ep.Owner == phoneKey(detail.Source+"+"+detail.ID) && recent(time.Now(), time.UnixMilli(ep.SavedMS), 10*time.Second) {
			return
		}
		a.load(func(ctx context.Context, client *apiClient) func() {
			entry, err := client.playbackEntry(ctx, detail.Source, detail.ID, special)
			return func() {
				if err != nil || a.historyRevision.Peek() != revision || client.scope.special(detail.Source) != special {
					return
				}
				// A late empty response must not clear a subsequent save.
				if latest, current := history.latest(detail); entry.Index == 0 && (latest.SaveTime != local.SaveTime || ep.Revision != current.Revision) {
					resume.Set(latest)
					return
				}
				resume.Set(client.sharedResume(history, detail, history.reconcile(detail, entry)))
			}
		})
	})

	return resume
}

func progressCaption(resume *ui.Signal[libraryEntry]) {
	ui.Show(func() bool { return resume.Get().Index > 0 }, func() {
		ui.Text(func() string {
			record := resume.Get()
			if record.finished() {
				return "已看完" + record.watchEpisodeLabel()
			}
			return "上次看到  " + record.watchLabel()
		}).Style(mutedStyle, s.FontSize(13))
	})
}

func (a *app) detailEpisodeGrid(detail *searchResult, v *phoneEpisodeView, resume *ui.Signal[libraryEntry]) {
	last := ui.NewMemo(func() int {
		record := resume.Get()
		if record.Index <= 0 {
			return -1
		}
		return episodeStartFor(record, detail, v.hidden.Get()).index
	})
	ui.Watch(last.Get, func(i, _ int) {
		v.focus = i
		if i >= 0 {
			v.focusGroup(i)
		}
	})
	ui.DynamicOn(last.Get, func(int) {
		v.render(detail, -1, func(target int) {
			pos := v.resume(target)
			if resume.Peek().Index-1 == target {
				pos = resume.Peek().restartOrResume()
			}
			a.openPlayback(*detail, target, pos)
		}, false)
	})
}
