package tvbox

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

const changesFile = "tvbox-watch-changes.json"

// WatchRemovalKey leaves no plain film ID after the user clears watch data.
// GoTube's 64-digit site keys have a device-specific 16-digit prefix. Older
// keys can be prefixed with the original subscription ID and a dot.
func WatchRemovalKey(kind, site, id string) string {
	if _, hash, ok := strings.Cut(site, "."); ok && len(hash) == 64 {
		site = hash
	}
	if len(site) == 64 {
		site = site[16:]
	}
	digest := sha256.Sum256([]byte(itemKey(site, id)))
	return kind + ":" + hex.EncodeToString(digest[:])
}

// WatchData is detached from the live store. Changes records timestamps for
// removed favorites/history and for skip rules and the danmaku source (including
// clears). Missing timestamps denote data written before sync was supported.
type WatchData struct {
	State     State
	Favorites []FavoriteEntry
	History   []HistoryEntry
	Changes   map[string]time.Time
}

func (s *Store) watchData() WatchData {
	changes := maps.Clone(s.changes)
	if changes == nil {
		changes = make(map[string]time.Time)
	}
	return WatchData{cloneState(s.state), slices.Clone(s.favorites), slices.Clone(s.history), changes}
}

func (s *Store) SnapshotWatch() WatchData {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.watchData()
}

// UpdateWatch serializes read/merge/write with both UI changes and delayed
// checkpoints. Publish only after all changed files have been replaced.
func (s *Store) UpdateWatch(edit func(*WatchData) error) error {
	s.historyWriteMu.Lock()
	defer s.historyWriteMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.watchData()
	if err := edit(&next); err != nil {
		return err
	}
	next.History = next.History[:min(maxHistory, len(next.History))]
	type change struct {
		name       string
		old, value any
	}
	written := []change{}
	for _, file := range []change{
		{stateFile, s.state, next.State},
		{favoritesFile, s.favorites, next.Favorites},
		{historyFile, s.history, next.History},
		{changesFile, s.changes, next.Changes},
	} {
		if reflect.DeepEqual(file.old, file.value) {
			continue
		}
		if err := s.write(file.name, file.value); err != nil {
			for _, prev := range written {
				err = errors.Join(err, s.write(prev.name, prev.old))
			}
			return err
		}
		written = append(written, file)
	}
	s.state, s.favorites, s.history, s.changes = next.State, next.Favorites, next.History, next.Changes
	return nil
}
