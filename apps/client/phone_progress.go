package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Shared across source changes, but never across accounts or source scopes.
type episodeCheckpoint struct {
	Seconds, Updated int64
	Owner            string  `json:"owner,omitempty"`
	SavedMS          int64   `json:"saved_ms,omitempty"`
	Duration         float64 `json:"duration,omitempty"`
	Finished         bool    `json:"finished,omitempty"`
	Pending          bool    `json:"pending,omitempty"`
	revision         uint64
}
type episodeHistory struct {
	file     string
	revision uint64
	shows    map[string]map[int]episodeCheckpoint
	diskTail chan struct{}
}

func newEpisodeHistory(store sessionStore, site, user string) *episodeHistory {
	h := &episodeHistory{shows: map[string]map[int]episodeCheckpoint{}}
	if d, ok := store.(*deviceStore); ok && d.dir != "" {
		h.file = filepath.Join(d.dir, "episodes-"+phoneKey(site, user)+".json")
		var shows map[string]map[int]episodeCheckpoint
		if b, err := os.ReadFile(h.file); err == nil && json.Unmarshal(b, &shows) == nil && shows != nil {
			h.shows = shows
			h.prune(time.Now().Unix())
		}
	}
	return h
}
func progressIdentity(d *searchResult) string {
	if d == nil || d.live || d.Source == "directplay" || len(d.Episodes) == 0 {
		return ""
	}
	if len(d.Episodes) == 1 {
		if d.Source == "" || d.ID == "" {
			return ""
		}
		return phoneKey("single", d.Source, d.ID)
	}
	if d.short {
		if d.Source == "" || d.ID == "" {
			return ""
		}
		return phoneKey("short", d.Source, d.ID)
	}
	if d.DoubanID > 0 {
		return phoneKey("douban", d.DoubanID)
	}
	if strings.TrimSpace(d.Title) == "" {
		return ""
	}
	return phoneKey(strings.ToLower(strings.TrimSpace(d.Title)), d.Year)
}
func (h *episodeHistory) prune(now int64) {
	for key, episodes := range h.shows {
		for index, ep := range episodes {
			if ep.Updated < now-120*24*3600 || (ep.Seconds < 1 && ep.SavedMS == 0) || index < 0 {
				delete(episodes, index)
			}
		}
		if len(episodes) == 0 {
			delete(h.shows, key)
		}
	}
	for len(h.shows) > 20 {
		oldest := ""
		var min int64
		for k, episodes := range h.shows {
			var last int64
			for _, ep := range episodes {
				last = max(last, ep.Updated)
			}
			if oldest == "" || last < min {
				oldest, min = k, last
			}
		}
		delete(h.shows, oldest)
	}
}
func (h *episodeHistory) position(key string, index int) int64 {
	if h == nil || key == "" {
		return 0
	}
	ep := h.shows[key][index]
	if ep.Finished || ep.Seconds <= 1 {
		return 0
	}
	return ep.Seconds
}

// The shared title key supports switching sources. Keep each episode's
// last writer separately so removing one source cannot clear another.
func (h *episodeHistory) checkpoint(item *searchResult, index int, seconds int64) func() error {
	return h.record(item, playRecord{Index: index + 1, PlayTime: float64(seconds), SaveTime: time.Now().UnixMilli()}, true)
}

func (h *episodeHistory) record(item *searchResult, record playRecord, pending bool) func() error {
	index := record.Index - 1
	key := progressIdentity(item)
	if h == nil || key == "" || index < 0 || index >= len(item.Episodes) || record.SaveTime <= 0 {
		return nil
	}
	now := time.Now().Unix()
	if h.shows[key] == nil {
		h.shows[key] = map[int]episodeCheckpoint{}
	}
	h.revision++
	h.shows[key][index] = episodeCheckpoint{
		Seconds: max(0, int64(record.PlayTime)), Updated: record.SaveTime / 1000,
		Owner: phoneKey(item.Source + "+" + item.ID), SavedMS: record.SaveTime,
		Duration: record.TotalTime, Finished: record.TotalTime > 0 && record.PlayTime >= record.TotalTime,
		Pending: pending, revision: h.revision,
	}
	h.prune(now)
	return h.snapshot()
}

// Enqueue from the UI thread. Local saves and deletions keep their order
// even when the site is unreachable or an upload is waiting for a timeout.
func (h *episodeHistory) persist(save func() error) {
	if save == nil {
		return
	}
	prev := h.diskTail
	done := make(chan struct{})
	h.diskTail = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		if err := save(); err != nil {
			log.Print("保存本机观看进度失败")
		}
	}()
}

func (h *episodeHistory) confirm(key string, index int, revision uint64) {
	ep, ok := h.shows[key][index]
	if !ok || !ep.Pending || ep.revision != revision {
		return
	}
	ep.Pending = false
	h.shows[key][index] = ep
	h.persist(h.snapshot())
}

type progressRemoval struct {
	history *episodeHistory
	owners  map[string]bool
	cutoff  uint64
}

// Capture the deletion boundary on the UI thread. Apply only after the
// server confirms the delete, preserving progress recorded in the meantime.
func (h *episodeHistory) prepareRemoval(keys []string) progressRemoval {
	if h == nil || len(keys) == 0 {
		return progressRemoval{}
	}
	cutoff := h.revision
	owners := make(map[string]bool, len(keys))
	for _, key := range keys {
		owners[phoneKey(key)] = true
	}
	return progressRemoval{history: h, owners: owners, cutoff: cutoff}
}

func (r progressRemoval) commit() func() error {
	h := r.history
	if h == nil {
		return nil
	}
	changed := false
	for show, episodes := range h.shows {
		for i, ep := range episodes {
			if ep.revision <= r.cutoff && r.owners[ep.Owner] {
				delete(episodes, i)
				changed = true
			}
		}
		if len(episodes) == 0 {
			delete(h.shows, show)
		}
	}
	if !changed {
		return nil
	}
	return h.snapshot()
}

func (a *app) historyRemoved(client *apiClient, removal progressRemoval) {
	if client != a.api {
		return
	}
	if removal.history != nil {
		removal.history.persist(removal.commit())
	}
	a.historyRevision.Set(a.historyRevision.Peek() + 1)
}

// Freeze the UI-owned map before passing a snapshot to the disk queue.
func (h *episodeHistory) snapshot() func() error {
	if h.file == "" {
		return nil
	}
	b, err := json.Marshal(h.shows)
	if err != nil {
		return nil
	}
	path := h.file
	return func() error {
		return writePhoneFile(path, b)
	}
}

func writePhoneFile(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), "gotube-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(b)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}

// Keep frequent local checkpoints without issuing a remote write on each tick.
// Both clocks use the media position, so a pause never schedules a timer.
type progressClock struct {
	local, remote int64
	started       bool
}

func (p *progressClock) due(v videoState) (save, upload bool) {
	if !v.Ready || v.Live || v.DurationMS <= 0 {
		return false, false
	}
	pos := v.PositionMS
	if !v.Ended && pos < 5000 && p.local < 5000 && p.remote < 5000 {
		return false, false
	}
	changed := func(previous int64) bool {
		return (v.Checkpoint && pos/1000 != previous/1000) || (v.Ended && pos != previous)
	}
	save = absMilliseconds(pos-p.local) >= 5000 || changed(p.local)
	upload = changed(p.remote) || (!p.started && save) || absMilliseconds(pos-p.remote) >= 30000
	if upload {
		p.remote = pos
		p.started = true
	}
	if save || upload {
		p.local = pos
	}
	return save || upload, upload
}
