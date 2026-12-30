package main

import (
	"crypto/cipher"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Shared across source changes, but never across accounts or source scopes.
type episodeCheckpoint struct {
	// One-based provider position when another episode already occupied the
	// local slot. Older records use their map key as the zero-based position.
	ProviderIndex int `json:"provider_index,omitempty"`
	// An unnamed episode after a trailer cannot share a slot with one
	// at the same index in an uninterrupted playlist.
	ExtrasBefore int `json:"extras_before,omitempty"`
	// Only the sealed pending summary is written to disk.
	Card    string `json:"card,omitempty"`
	preview *libraryEntry
	Number  string `json:"number,omitempty"`
	Series  string `json:"series,omitempty"`
	Label   string `json:"label,omitempty"`
	Douban  int64  `json:"douban,omitempty"`

	Seconds, Updated int64
	Owner            string  `json:"owner,omitempty"`
	SavedMS          int64   `json:"saved_ms,omitempty"`
	Duration         float64 `json:"duration,omitempty"`
	Finished         bool    `json:"finished,omitempty"`
	Pending          bool    `json:"pending,omitempty"`
	Revision         uint64  `json:"revision,omitempty"`
}

func (ep episodeCheckpoint) providerSlot(slot int) int {
	if ep.ProviderIndex > 0 {
		return ep.ProviderIndex - 1
	}
	return slot
}

type episodeHistory struct {
	cards    cipher.AEAD
	file     string
	revision uint64
	shows    map[string]map[int]episodeCheckpoint
	diskTail chan struct{}
}

func newEpisodeHistory(store sessionStore, site, user string) *episodeHistory {
	h := &episodeHistory{shows: map[string]map[int]episodeCheckpoint{}}
	if d, ok := store.(*deviceStore); ok && d.dir != "" {
		h.cards = d.historyCards
		h.file = filepath.Join(d.dir, "episodes-"+phoneKey(site, user)+".json")
		var shows map[string]map[int]episodeCheckpoint
		if b, err := os.ReadFile(h.file); err == nil && json.Unmarshal(b, &shows) == nil && shows != nil {
			h.shows = shows
			h.prune(time.Now().Unix())
			// Preserve ordering for equal millisecond timestamps across restarts.
			for _, eps := range h.shows {
				for i, ep := range eps {
					if ep.Card != "" {
						ep.preview = h.restorePreview(ep, ep.providerSlot(i))
						eps[i] = ep
					}
					h.revision = max(h.revision, ep.Revision)
				}
			}
		}
	}
	return h
}

// Keep the original storage key for existing installs. This secondary key
// bridges a missing Douban ID without saving the title or a provider URL.
func progressSeries(d *searchResult) string {
	if d.short || d.live || len(d.Episodes) == 1 || !knownYear(d.Year) || watchTitleKey(d.Title) == "" {
		return ""
	}
	return phoneKey("series", watchTitleKey(d.Title), strings.TrimSpace(d.Year))
}

// Only keep explicit numbering, never URLs or free-form descriptions.
func numberedEpisode(raw string) string {
	if len(raw) > 512 {
		return ""
	}
	s := episodeLabelNotation(strings.ToUpper(raw))
	// TVBox drive providers may use the file name as the entire label.
	// Strip one video suffix only. Never infer an episode from a path,
	// a signed URL or a bare year/resolution such as 2026.mkv.
	if dot := strings.LastIndexByte(s, '.'); dot > 0 {
		switch s[dot:] {
		case ".MP4", ".MKV", ".M4V", ".AVI", ".MOV", ".WEBM", ".TS", ".M2TS", ".FLV", ".RMVB":
			s = strings.TrimSpace(s[:dot])
			if strings.ContainsAny(s, "/\\?#") || len(s) > 3 && strings.Trim(s, "0123456789") == "" {
				return ""
			}
			if m := fileSeasonMarker.FindStringSubmatchIndex(s); m != nil {
				prefix, suffix := s[:m[2]], s[m[3]:]
				if fileEpisodeConflict.MatchString(prefix) || episodeExtra.MatchString(prefix) {
					return ""
				}
				if fileQualitySuffix.MatchString(suffix) {
					return s[m[2]:m[3]]
				}
				if prefix != "" || fileEpisodeConflict.MatchString(suffix) {
					return ""
				}
			}
		}
	}
	// Only carry the marker across sources. A preview, split episode or
	// range is not interchangeable with the full numbered episode.
	if m := titledEpisode.FindStringSubmatch(s); m != nil {
		title := strings.TrimLeft(strings.TrimSpace(s[len(m[0]):]), " -—–:：")
		if title == "" || strings.Contains(title, "://") || episodeExtra.MatchString(title) {
			return ""
		}
		s = m[1]
	}
	if len(s) > 64 || splitEpisodeDigits.MatchString(s) {
		return ""
	}
	s = titleKey(s)
	if episodeNumber.MatchString(s) || seasonEpisode.MatchString(s) {
		return s
	}
	return ""
}

func historyEpisodeLabel(d *searchResult, index int) string {
	if d.short || len(d.Episodes) < 2 || index < 0 || index >= len(d.EpisodeTitles) {
		return ""
	}
	return numberedEpisode(d.EpisodeTitles[index])
}

func progressLabel(d *searchResult, index int) string {
	if index >= len(d.EpisodeTitles) {
		return ""
	}
	label := episodeKey(*d, index)
	if label == "" || atoi(label) == index+1 {
		return ""
	}
	return phoneKey("episode", label)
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

// A reordered provider can put episode 3 in the slot used by episode 1
// elsewhere. Keep those writes separate without renumbering API records.
func progressStorageKey(d *searchResult, index int) string {
	key := progressIdentity(d)
	if key != "" && rawEpisode(d, index) == "" && extrasBefore(d, index) > 0 {
		// Group every shifted slot of this source together: the retention
		// limit counts shows, not the number of trailers in one show.
		return phoneKey("offset", key, d.Source, d.ID)
	}
	if key != "" && progressSeries(d) != "" && historyEpisodeLabel(d, index) != "" && progressLabel(d, index) != "" {
		return phoneKey("ordered", key, d.Source, d.ID)
	}
	return key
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
	key := progressStorageKey(item, index)
	if h == nil || key == "" || index < 0 || index >= len(item.Episodes) || record.SaveTime <= 0 {
		return nil
	}
	now := time.Now().Unix()
	if h.shows[key] == nil {
		h.shows[key] = map[int]episodeCheckpoint{}
	}
	h.revision++
	var preview *libraryEntry
	if pending && record.Title != "" && item.ID != "" && item.Source != "" {
		preview = &libraryEntry{Source: item.Source, ID: item.ID, playRecord: record}
	}
	ep := episodeCheckpoint{
		preview: preview,
		Number:  historyEpisodeLabel(item, index), Series: progressSeries(item), Label: progressLabel(item, index), Douban: item.DoubanID,
		Seconds: max(0, int64(record.PlayTime)), Updated: record.SaveTime / 1000,
		Owner: phoneKey(item.Source + "+" + item.ID), SavedMS: record.SaveTime,
		Duration: record.TotalTime, Finished: record.TotalTime > 0 && record.PlayTime >= record.TotalTime,
		Pending: pending, Revision: h.revision,
	}
	if rawEpisode(item, index) == "" {
		ep.ExtrasBefore = extrasBefore(item, index)
	}
	// Retain just the latest pending card per source, not one per episode.
	for _, eps := range h.shows {
		for i, old := range eps {
			if old.Owner == ep.Owner && (old.Card != "" || old.preview != nil) {
				old.Card = ""
				old.preview = nil
				eps[i] = old
			}
		}
	}
	ep.Card = h.sealPreview(ep, index)
	slot := index
	if old := h.shows[key][index]; old.Owner == ep.Owner && ep.Number != "" && old.Number != "" && old.Number != ep.Number {
		// A new release can reuse yesterday's slot. Preserve the previous
		// episode and update the same overflow record on subsequent saves.
		slot = len(item.Episodes)
		for i, prior := range h.shows[key] {
			if prior.Owner == ep.Owner && prior.Number == ep.Number {
				slot = i
				break
			}
			slot = max(slot, i+1)
		}
		ep.ProviderIndex = index + 1
	}
	h.shows[key][slot] = ep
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
	slot := index
	ep := h.shows[key][slot]
	if ep.Revision != revision {
		for i, other := range h.shows[key] {
			if other.Revision == revision && other.providerSlot(i) == index {
				slot, ep = i, other
				break
			}
		}
	}
	if !ep.Pending || ep.Revision != revision || ep.providerSlot(slot) != index {
		return
	}
	ep.Pending = false
	ep.preview = nil
	ep.Card = ""
	h.shows[key][slot] = ep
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
			if ep.Revision <= r.cutoff && r.owners[ep.Owner] {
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
	h.revision++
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
