package main

import (
	"crypto/rand"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Both directions use the same merge. Keep stable IDs in the cloud and
// translate them to this profile's IDs only when applying the result.
func syncMerge(local, remote []byte) ([]byte, error) {
	from, err := decodeSyncFile(local)
	if err != nil {
		return nil, err
	}
	to := syncFile{Version: 1}
	if len(remote) != 0 {
		to, err = decodeSyncFile(remote)
		if err != nil {
			return nil, err
		}
	}
	mergeSyncFile(&to, from, syncAll, false)
	return encodeSyncFile(to)
}

func syncRestore(p vodProfile, w *tvbox.Store, raw []byte, mask int) (tvbox.State, error) {
	if mask <= 0 || mask&^syncAll != 0 {
		return tvbox.State{}, errors.New("请选择要恢复的项目")
	}
	if p.dir == "" || w == nil {
		return tvbox.State{}, errVODWrite
	}
	from, err := decodeSyncFile(raw)
	if err != nil {
		return tvbox.State{}, err
	}
	syncProfileMu.Lock()
	defer syncProfileMu.Unlock()

	subs, libs := tvbox.NewStore(p.dir), libraryStore(p.dir)
	before, libBefore := subs.LoadState(), libs.LoadState()
	st, libState := subs.LoadState(), libs.LoadState()
	if mask&syncSubscriptions == 0 && mask&(syncHistory|syncFavorites) != 0 {
		configured := map[string]bool{}
		for _, s := range st.Subscriptions {
			configured[s.URL] = true
		}
		available := map[string]bool{}
		for _, s := range from.State.Subscriptions {
			available[s.ID] = configured[s.URL]
		}
		missingHistory := mask&syncHistory != 0 && slices.ContainsFunc(from.History, func(h tvbox.HistoryEntry) bool { return !available[h.SubscriptionID] })
		missingFavorites := mask&syncFavorites != 0 && slices.ContainsFunc(from.Favorites, func(f tvbox.FavoriteEntry) bool { return !available[f.SubscriptionID] })
		if missingHistory || missingFavorites {
			return before, errors.New("本机缺少收藏或历史对应的订阅，请同时勾选恢复订阅")
		}
	}
	var wroteSubs, wroteLib bool
	err = w.UpdateWatch(func(d *tvbox.WatchData) error {
		to := syncFile{1, st, d.Favorites, d.History, d.Changes}
		to.State.Libraries = libState.Libraries
		to.State.SkipRules, to.State.DanmakuSource = d.State.SkipRules, d.State.DanmakuSource
		mergeSyncFile(&to, from, mask, true)

		d.History, d.Favorites, d.Changes = to.History, to.Favorites, to.Changes
		d.State.SkipRules, d.State.DanmakuSource = to.State.SkipRules, to.State.DanmakuSource
		st.Subscriptions, st.ActiveSubID = to.State.Subscriptions, to.State.ActiveSubID
		st.ActiveDepotURL, st.ActiveSiteKey = to.State.ActiveDepotURL, to.State.ActiveSiteKey
		libState.Libraries = to.State.Libraries
		if !reflect.DeepEqual(before, st) {
			if err := subs.SaveState(st); err != nil {
				return err
			}
			wroteSubs = true
		}
		if !reflect.DeepEqual(libBefore, libState) {
			if err := libs.SaveState(libState); err != nil {
				return err
			}
			wroteLib = true
		}
		return nil
	})
	if err != nil {
		// The watch store rolls its own files back. Restore earlier writes too.
		var undo error
		if wroteSubs {
			undo = subs.SaveState(before)
		}
		if wroteLib {
			undo = errors.Join(undo, libs.SaveState(libBefore))
		}
		if undo != nil {
			return before, errors.New("恢复失败，部分配置未能回滚，请重新加载并检查本机存储")
		}
		return before, errVODWrite
	}
	return st, nil
}

func mergeSyncFile(to *syncFile, from syncFile, mask int, device bool) {
	ids := map[string]string{}
	byURL, used := map[string]int{}, map[string]bool{}
	for i, s := range to.State.Subscriptions {
		byURL[s.URL], used[s.ID] = i, true
	}
	for _, s := range from.State.Subscriptions {
		old := s.ID
		i, exists := byURL[s.URL]
		if !exists {
			if mask&syncSubscriptions == 0 {
				continue
			}
			if device {
				s.ID = rand.Text()
			} else if used[s.ID] {
				s.ID = phoneKey(s.ID, s.URL)
			}
			used[s.ID] = true
			i = len(to.State.Subscriptions)
			to.State.Subscriptions = append(to.State.Subscriptions, s)
		} else if mask&syncSubscriptions != 0 {
			local := &to.State.Subscriptions[i]
			if !s.UpdatedAt.Before(local.UpdatedAt) && s.Name != "" {
				local.Name, local.UpdatedAt = s.Name, s.UpdatedAt
			}
		}
		ids[old] = to.State.Subscriptions[i].ID
	}
	if mask&syncSubscriptions != 0 {
		if active := ids[from.State.ActiveSubID]; active != "" {
			to.State.ActiveSubID, to.State.ActiveDepotURL, to.State.ActiveSiteKey = active, from.State.ActiveDepotURL, from.State.ActiveSiteKey
		} else if to.State.ActiveSubID == "" && len(to.State.Subscriptions) > 0 {
			to.State.ActiveSubID = to.State.Subscriptions[0].ID
		}
	}
	if mask&syncLibraries != 0 {
		existing := map[string]bool{}
		for _, l := range to.State.Libraries {
			existing[syncLibraryID(l)] = true
		}
		for _, l := range from.State.Libraries {
			if !existing[syncLibraryID(l)] {
				to.State.Libraries = append(to.State.Libraries, l)
			}
		}
	}
	rebindSyncWatch(&from, ids)
	if to.Changes == nil {
		to.Changes = map[string]time.Time{}
	}
	if mask&syncPreferences != 0 {
		if to.State.SkipRules == nil {
			to.State.SkipRules = map[string]tvbox.SkipRule{}
		}
		for k, rule := range from.State.SkipRules {
			if !from.Changes["s:"+k].Before(to.Changes["s:"+k]) {
				to.State.SkipRules[k] = rule
			}
		}
		t := from.Changes["danmaku"]
		if (!t.IsZero() || from.State.DanmakuSource != "") && !t.Before(to.Changes["danmaku"]) {
			to.State.DanmakuSource = from.State.DanmakuSource
		}
	}
	for k, t := range from.Changes {
		kind, item, _ := strings.Cut(k, ":")
		bit := map[string]int{"s": syncPreferences, "danmaku": syncPreferences, "f": syncFavorites, "h": syncHistory}[kind]
		if mask&bit == 0 || !t.After(to.Changes[k]) {
			continue
		}
		to.Changes[k] = t
		if kind == "s" {
			if _, ok := from.State.SkipRules[item]; !ok {
				delete(to.State.SkipRules, item)
			}
		}
	}
	if mask&syncFavorites != 0 {
		to.Favorites = mergeWatchRows(to.Favorites, from.Favorites, to.Changes, func(f tvbox.FavoriteEntry) (string, time.Time) {
			return tvbox.WatchRemovalKey("f", f.SiteKey, f.VodID), f.AddedAt
		})
	}
	if mask&syncHistory != 0 {
		to.History = mergeWatchRows(to.History, from.History, to.Changes, func(h tvbox.HistoryEntry) (string, time.Time) {
			return tvbox.WatchRemovalKey("h", h.SiteKey, h.VodID), h.UpdatedAt
		})
		to.History = to.History[:min(len(to.History), 200)]
	}
}

// A history-only restore may target an already configured subscription.
// Skip absent subscriptions rather than creating dangling bookmarks.
func rebindSyncWatch(b *syncFile, ids map[string]string) {
	prefixes, aliases := map[string]string{}, map[string]string{}
	for old, id := range ids {
		prefixes[phoneKey(old)[:16]] = phoneKey(id)[:16]
	}
	rebind := func(key, old string) string {
		if len(key) == 64 {
			if prefix, ok := prefixes[key[:16]]; ok {
				return prefix + key[16:]
			}
		}
		// Older recordings included the local ID inside a one-way hash.
		// Retain that ID for verification when reopening the original site.
		if id, hash, ok := strings.Cut(key, "."); ok {
			if id == ids[old] {
				return hash
			}
			return key
		}
		if ids[old] != old {
			return old + "." + key
		}
		return key
	}
	b.Favorites = slices.DeleteFunc(b.Favorites, func(f tvbox.FavoriteEntry) bool { return ids[f.SubscriptionID] == "" })
	for i, f := range b.Favorites {
		key := rebind(f.SiteKey, f.SubscriptionID)
		aliases[f.SiteKey] = key
		b.Favorites[i].SiteKey, b.Favorites[i].SubscriptionID = key, ids[f.SubscriptionID]
	}
	b.History = slices.DeleteFunc(b.History, func(h tvbox.HistoryEntry) bool { return ids[h.SubscriptionID] == "" })
	for i, h := range b.History {
		key := rebind(h.SiteKey, h.SubscriptionID)
		aliases[h.SiteKey] = key
		b.History[i].SiteKey, b.History[i].SubscriptionID = key, ids[h.SubscriptionID]
	}
	translate := func(item string) string {
		site, id, ok := strings.Cut(item, ":")
		if !ok {
			return item
		}
		if key, found := aliases[site]; found {
			site = key
		} else if len(site) == 64 {
			if prefix, found := prefixes[site[:16]]; found {
				site = prefix + site[16:]
			}
		}
		return site + ":" + id
	}
	rules := map[string]tvbox.SkipRule{}
	for k, v := range b.State.SkipRules {
		rules[translate(k)] = v
	}
	b.State.SkipRules = rules
	changes := map[string]time.Time{}
	for k, t := range b.Changes {
		if kind, item, ok := strings.Cut(k, ":"); ok {
			k = kind + ":" + translate(item)
		}
		changes[k] = t
	}
	b.Changes = changes
}

func mergeWatchRows[T any](local, remote []T, changes map[string]time.Time, identify func(T) (string, time.Time)) []T {
	rows := map[string]T{}
	for _, batch := range [][]T{local, remote} {
		for _, row := range batch {
			key, t := identify(row)
			if removed, ok := changes[key]; ok {
				if !t.After(removed) {
					continue
				}
				delete(changes, key)
			}
			if old, ok := rows[key]; ok {
				if _, prev := identify(old); !t.After(prev) {
					continue
				}
			}
			rows[key] = row
		}
	}
	return slices.SortedFunc(maps.Values(rows), func(a, b T) int {
		ka, ta := identify(a)
		kb, tb := identify(b)
		if ta.Equal(tb) {
			return strings.Compare(ka, kb)
		}
		return tb.Compare(ta)
	})
}
