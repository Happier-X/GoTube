package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

const (
	syncSubscriptions = 1 << iota
	syncLibraries
	syncPreferences
	syncFavorites
	syncHistory
	syncAll = 31
)

type syncFile struct {
	Version   int                   `json:"version"`
	State     tvbox.State           `json:"state"`
	Favorites []tvbox.FavoriteEntry `json:"favorites,omitempty"`
	History   []tvbox.HistoryEntry  `json:"history,omitempty"`
	Changes   map[string]time.Time  `json:"changes,omitempty"`
}

var (
	syncProfileMu sync.Mutex
	errSyncFile   = errors.New("请选择 8 MiB 以内的 GoTube 备份或旧版 TVBox 订阅备份")
)

func syncSnapshot(p vodProfile, w *tvbox.Store) ([]byte, error) {
	if p.dir == "" || w == nil {
		return nil, errVODWrite
	}
	syncProfileMu.Lock()
	defer syncProfileMu.Unlock()
	d := w.SnapshotWatch()
	st := tvbox.NewStore(p.dir).LoadState()
	st.Libraries = libraryStore(p.dir).LoadState().Libraries
	st.SkipRules, st.DanmakuSource = d.State.SkipRules, d.State.DanmakuSource
	return encodeSyncFile(syncFile{1, st, d.Favorites, d.History, d.Changes})
}

func syncPreview(raw []byte) (string, error) {
	b, err := decodeSyncFile(raw)
	if err != nil {
		return "", err
	}
	danmaku := "无"
	if b.State.DanmakuSource != "" {
		danmaku = "有"
	}
	return fmt.Sprintf("订阅 %d 条 · 媒体库 %d 个 · 片头片尾 %d 条 · 弹幕源%s · 收藏 %d 条 · 历史 %d 条",
		len(b.State.Subscriptions), len(b.State.Libraries), len(b.State.SkipRules), danmaku, len(b.Favorites), len(b.History)), nil
}

func encodeSyncFile(b syncFile) ([]byte, error) {
	clean, err := portableSyncFile(b)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(clean)
	if err != nil || len(raw) > tvbox.BackupMaxBytes {
		return nil, errSyncFile
	}
	return raw, nil
}

func decodeSyncFile(raw []byte) (syncFile, error) {
	var b syncFile
	raw = bytes.TrimPrefix(raw, []byte("\uFEFF"))
	if len(raw) > tvbox.BackupMaxBytes || json.Unmarshal(raw, &b) != nil {
		return syncFile{}, errSyncFile
	}
	switch b.Version {
	case 0:
		// Old subscription-only files never carry watch data or credentials.
		legacy, err := parseVODBackup(string(raw))
		if err != nil {
			return syncFile{}, err
		}
		return syncFile{Version: 1, State: legacy.state}, nil
	case 1:
		if b.State.Subscriptions == nil && len(b.Favorites)+len(b.History)+len(b.State.Libraries)+len(b.State.SkipRules)+len(b.Changes) == 0 && b.State.DanmakuSource == "" {
			return syncFile{}, errSyncFile
		}
		return portableSyncFile(b)
	default:
		return syncFile{}, errors.New("备份版本不受支持，请更新 GoTube")
	}
}

func syncDepot(depot string) bool {
	if depot == "" {
		return true
	}
	for _, part := range strings.Split(depot, "\n") {
		if !allowedVOD(part) {
			return false
		}
	}
	return true
}

func syncHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func syncSubID(s string) bool {
	return len(s) <= 64 && !strings.Contains(s, ".") && watchID(s) && strings.IndexFunc(s, unicode.IsSpace) < 0
}

func syncSite(s string) bool {
	id, hash, legacy := strings.Cut(s, ".")
	if legacy {
		return syncSubID(id) && syncHash(hash)
	}
	return syncHash(s)
}

func syncItemKey(k string) bool {
	site, id, ok := strings.Cut(k, ":")
	return ok && syncSite(site) && watchID(id)
}

func syncLibraryID(lib tvbox.RemoteLibrary) string {
	return "saved-" + phoneKey(lib.Kind, lib.BaseURL)
}

// Use the same allowlist on both sides of the wire. A device cannot export
// credentials, and importing an edited file cannot grant plugin permissions,
// replace a keychain reference, or inject executable paths and headers.
func portableSyncFile(in syncFile) (syncFile, error) {
	st := in.State
	if len(st.Subscriptions) > 1000 || len(st.Libraries) > 1000 {
		return syncFile{}, errors.New("订阅或媒体库超过 1000 条")
	}
	b := syncFile{Version: 1, State: tvbox.State{Subscriptions: []tvbox.Subscription{}}, Changes: map[string]time.Time{}}
	ids, urls := map[string]bool{}, map[string]bool{}
	for _, sub := range st.Subscriptions {
		lib, err := publicLibrary(sub.URL, livePlaylist)
		if !syncSubID(sub.ID) || err != nil {
			continue
		}
		if len(sub.Name) > 256 || strings.ContainsAny(sub.Name, "?=&") || strings.Contains(sub.Name, "://") || strings.IndexFunc(sub.Name, unicode.IsControl) >= 0 {
			sub.Name = lib.Name
		}
		if ids[sub.ID] || urls[sub.URL] {
			return syncFile{}, errors.New("备份包含重复订阅标识或地址")
		}
		ids[sub.ID], urls[sub.URL] = true, true
		sub.UserAgent = ""
		b.State.Subscriptions = append(b.State.Subscriptions, sub)
		if sub.ID == st.ActiveSubID {
			b.State.ActiveSubID = sub.ID
			if syncDepot(st.ActiveDepotURL) {
				b.State.ActiveDepotURL = st.ActiveDepotURL
			}
			if watchID(st.ActiveSiteKey) {
				b.State.ActiveSiteKey = st.ActiveSiteKey
			}
		}
	}
	libs := map[string]bool{}
	for _, lib := range st.Libraries {
		clean, err := publicLibrary(lib.BaseURL, lib.Kind)
		if err != nil || clean.Kind == livePlaylist {
			continue
		}
		clean.ID = syncLibraryID(clean)
		if libs[clean.ID] {
			continue
		}
		libs[clean.ID] = true
		clean.Name = firstNonempty(watchText(lib.Name), clean.Name)
		clean.AddedAt = lib.AddedAt
		b.State.Libraries = append(b.State.Libraries, clean)
	}
	if allowedVOD(st.DanmakuSource) && tvbox.ValidDanmakuSource(st.DanmakuSource) {
		b.State.DanmakuSource = st.DanmakuSource
	}
	b.State.SkipRules = map[string]tvbox.SkipRule{}
	for k, v := range st.SkipRules {
		if syncItemKey(k) && v.IntroSec >= 0 && v.IntroSec <= 600 && v.OutroSec >= 0 && v.OutroSec <= 600 {
			b.State.SkipRules[k] = v
		}
	}
	valid := func(f tvbox.FavoriteEntry) bool {
		return ids[f.SubscriptionID] && syncDepot(f.Depot) && watchID(f.VodID) && syncSite(f.SiteKey) && watchText(f.Title) != ""
	}
	for _, f := range in.Favorites {
		if !valid(f) {
			continue
		}
		f.CoverURL, f.Remarks = "", ""
		f.Title, f.SiteName = watchText(f.Title), watchText(f.SiteName)
		b.Favorites = append(b.Favorites, f)
	}
	for _, h := range in.History {
		if !valid(vodBookmark(h)) || h.EpisodeIdx < 0 || h.Position < 0 || h.Duration < 0 {
			continue
		}
		h.CoverURL = ""
		h.Title, h.SiteName = watchText(h.Title), watchText(h.SiteName)
		h.RouteFlag, h.EpisodeName, h.Quality = watchText(h.RouteFlag), watchText(h.EpisodeName), watchText(h.Quality)
		if !syncHash(h.EpisodeKey) {
			h.EpisodeKey = ""
		}
		b.History = append(b.History, h)
	}
	for k, t := range in.Changes {
		kind, item, _ := strings.Cut(k, ":")
		switch {
		case k == "danmaku":
			if st.DanmakuSource != "" && b.State.DanmakuSource == "" {
				continue
			}
		case (kind == "f" || kind == "h") && syncHash(item):
		case kind == "s" && syncItemKey(item):
			_, has := st.SkipRules[item]
			if _, valid := b.State.SkipRules[item]; has && !valid {
				continue
			}
		default:
			continue
		}
		b.Changes[k] = t
	}
	return b, nil
}
