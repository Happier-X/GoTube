package main

import (
	"context"
	"fmt"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type episodeStart struct {
	index   int
	seconds int64
	label   string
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
func episodeStartFor(record libraryEntry, count int, hidden map[int]bool) episodeStart {
	first := nextVisible(-1, count, hidden)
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
	if next := nextVisible(i, count, hidden); next < count {
		return episodeStart{next, 0, fmt.Sprintf("播放第 %d 集", next+1)}
	}
	if !hidden[i] {
		return episodeStart{i, 0, "重新播放"}
	}
	return episodeStart{first, 0, "立即播放"}
}

func (a *app) phonePlayAction(detail *searchResult, view *phoneEpisodeView, resume *ui.Signal[libraryEntry]) {
	plan := ui.NewMemo(func() episodeStart { return episodeStartFor(resume.Get(), len(detail.Episodes), view.hidden.Get()) })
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
	var latest episodeCheckpoint
	var result libraryEntry
	if h == nil || detail == nil || detail.live || detail.Source == "directplay" || detail.Source == "" || detail.ID == "" {
		return result, latest
	}
	owner := phoneKey(detail.Source + "+" + detail.ID)
	key := progressIdentity(detail)
	count := len(detail.Episodes)
	for show, episodes := range h.shows {
		if count > 0 && show != key {
			continue
		}
		for index, ep := range episodes {
			if index < 0 || (count > 0 && index >= count) {
				continue
			}
			if ep.Owner != owner && (count == 0 || detail.short || (detail.DoubanID <= 0 && !knownYear(detail.Year))) {
				continue
			}
			saved := ep.SavedMS
			if saved == 0 {
				saved = ep.Updated * 1000
			}
			if saved < result.SaveTime || (saved == result.SaveTime && ep.revision <= latest.revision) {
				continue
			}
			latest = ep
			result = libraryEntry{Source: detail.Source, ID: detail.ID,
				Index: index + 1, TotalEpisodes: count, PlayTime: float64(ep.Seconds), TotalTime: ep.Duration, SaveTime: saved}
			if ep.Finished {
				result.PlayTime = ep.Duration
			}
		}
	}
	return result, latest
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
	if cloud.Index > len(detail.Episodes) || (local.Index > 0 && cloud.SaveTime <= local.SaveTime) {
		return local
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
		resume.Set(local)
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
				if latest, current := history.latest(detail); entry.Index == 0 && (latest.SaveTime != local.SaveTime || ep.revision != current.revision) {
					resume.Set(latest)
					return
				}
				resume.Set(history.reconcile(detail, entry))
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
				return fmt.Sprintf("已看完第 %d 集", record.Index)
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
		return episodeStartFor(record, len(detail.Episodes), v.hidden.Get()).index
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
