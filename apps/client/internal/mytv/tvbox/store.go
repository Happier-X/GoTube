// Ported from MyDouyin ce63a428cf4f (Apache-2.0). GoTube adapted internal imports. See ../NOTICE.
package tvbox

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/securestore"
)

const (
	stateFile     = "tvbox-state.json"
	historyFile   = "tvbox-history.json"
	favoritesFile = "tvbox-favorites.json"
	maxHistory    = 200
)

// historySaveDelay is the debounce window for coalescing TVBox history saves.
var historySaveDelay = 1500 * time.Millisecond

// Store persists TVBox subscriptions, watch history, and favorites in
// ProfileDir. With an empty dir it keeps everything in memory only.
type Store struct {
	dir       string
	baseDir   string
	mu        sync.RWMutex
	state     State
	history   []HistoryEntry
	favorites []FavoriteEntry
	changes   map[string]time.Time

	historyWriteMu sync.Mutex
	historyTimer   *time.Timer
	historyGen     uint64
	historyDirty   bool
}

// NewStore loads any existing files from profileDir; missing or corrupt files
// start empty.
func NewStore(profileDir string) *Store {
	s := &Store{dir: profileDir, changes: make(map[string]time.Time)}
	if profileDir != "" {
		s.baseDir = existingAncestorDir(profileDir)
		readJSON(filepath.Join(profileDir, stateFile), &s.state)
		readJSON(filepath.Join(profileDir, historyFile), &s.history)
		readJSON(filepath.Join(profileDir, favoritesFile), &s.favorites)
		readJSON(filepath.Join(profileDir, changesFile), &s.changes)
	}
	return s
}

// Rewrite has edit change one of the store's files, by its name, as the file
// has it. Nil from edit leaves it alone.
func (s *Store) Rewrite(name string, edit func([]byte) []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var v any
	switch name {
	case stateFile:
		v = &s.state
	case historyFile:
		v = &s.history
	case favoritesFile:
		v = &s.favorites
	default:
		return errors.New("tvbox: no file " + name)
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if raw = edit(raw); raw == nil {
		return nil
	}
	switch name {
	case stateFile:
		var st State
		if err := json.Unmarshal(raw, &st); err != nil {
			return err
		}
		active := func(sub Subscription) bool { return sub.ID == st.ActiveSubID }
		gone := slices.ContainsFunc(s.state.Subscriptions, active) && !slices.ContainsFunc(st.Subscriptions, active)
		if gone || st.ActiveSubID == "" {
			st.ActiveSubID, st.ActiveDepotURL, st.ActiveSiteKey = "", "", ""
			if len(st.Subscriptions) > 0 {
				st.ActiveSubID = st.Subscriptions[0].ID
			}
		}
		s.state = st
		return s.write(stateFile, s.state)
	case historyFile:
		var h []HistoryEntry
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		s.history = h[:min(len(h), maxHistory)]
		return s.write(historyFile, s.history)
	}
	var f []FavoriteEntry
	if err := json.Unmarshal(raw, &f); err != nil {
		return err
	}
	s.favorites = f
	return s.write(favoritesFile, s.favorites)
}

func existingAncestorDir(dir string) string {
	for cur := filepath.Clean(dir); cur != ""; {
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func (s *Store) LoadState() State {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return cloneState(s.state)
}

func (s *Store) SaveState(st State) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state = cloneState(st)
	return s.write(stateFile, s.state)
}

// AddSubscription adds rawURL (or renames/refreshes it when already present)
// and makes it active when nothing is active yet. Existing UserAgent is kept
// when updating an existing subscription by URL.
func (s *Store) AddSubscription(name, rawURL string) (Subscription, State, error) {
	return s.addSubscription(name, rawURL, "", false)
}

// AddSubscriptionWithUA adds rawURL with an optional custom User-Agent (or
// updates the existing subscription's name and User-Agent when rawURL is
// already present).
func (s *Store) AddSubscriptionWithUA(name, rawURL, userAgent string) (Subscription, State, error) {
	return s.addSubscription(name, rawURL, userAgent, true)
}

func (s *Store) addSubscription(name, rawURL, userAgent string, setUA bool) (Subscription, State, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return Subscription{}, s.LoadState(), ErrEmptySubscription
	}
	name = strings.TrimSpace(name)
	userAgent = strings.TrimSpace(userAgent)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	var sub Subscription
	found := false
	for i := range s.state.Subscriptions {
		if s.state.Subscriptions[i].URL == rawURL {
			if name != "" {
				s.state.Subscriptions[i].Name = name
			}
			if setUA {
				s.state.Subscriptions[i].UserAgent = userAgent
			}
			s.state.Subscriptions[i].UpdatedAt = now
			sub, found = s.state.Subscriptions[i], true
			break
		}
	}
	if !found {
		sub = Subscription{
			ID:        newID(),
			Name:      firstNonEmpty(name, subscriptionName(rawURL)),
			URL:       rawURL,
			UserAgent: userAgent,
			AddedAt:   now,
		}
		s.state.Subscriptions = append(s.state.Subscriptions, sub)
	}
	if s.state.ActiveSubID == "" {
		s.state.ActiveSubID = sub.ID
	}
	return sub, cloneState(s.state), s.write(stateFile, s.state)
}

// SetSubscriptionUserAgent updates (or clears when empty) the custom User-Agent
// stored on subscription id.
func (s *Store) SetSubscriptionUserAgent(id, userAgent string) (Subscription, State, error) {
	userAgent = strings.TrimSpace(userAgent)
	now := time.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.state.Subscriptions {
		if s.state.Subscriptions[i].ID == id {
			s.state.Subscriptions[i].UserAgent = userAgent
			s.state.Subscriptions[i].UpdatedAt = now
			sub := s.state.Subscriptions[i]
			return sub, cloneState(s.state), s.write(stateFile, s.state)
		}
	}
	return Subscription{}, cloneState(s.state), ErrEmptySubscription
}

// RemoveSubscription deletes id; removing the active one activates the first
// remaining subscription and clears depot/site selection.
func (s *Store) RemoveSubscription(id string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	subs := s.state.Subscriptions[:0:0]
	for _, sub := range s.state.Subscriptions {
		if sub.ID != id {
			subs = append(subs, sub)
		}
	}
	s.state.Subscriptions = subs
	if s.state.ActiveSubID == id {
		s.state.ActiveSubID, s.state.ActiveDepotURL, s.state.ActiveSiteKey = "", "", ""
		if len(subs) > 0 {
			s.state.ActiveSubID = subs[0].ID
		}
	}
	return cloneState(s.state), s.write(stateFile, s.state)
}

// AddLibrary saves lib with a normalized BaseURL and RootPath: it replaces the
// library with the same ID, or appends a new one with a fresh ID.
func (s *Store) AddLibrary(lib RemoteLibrary) (RemoteLibrary, State, error) {
	base, err := normalizeBaseURL(lib.BaseURL)
	if err != nil {
		return lib, s.LoadState(), err
	}
	lib.BaseURL = base
	if lib.Kind != RemoteWebDAV {
		lib.Kind = RemoteOpenList
	}
	lib.Name = firstNonEmpty(lib.Name, subscriptionName(base))
	lib.Username, lib.Token = strings.TrimSpace(lib.Username), strings.TrimSpace(lib.Token)
	lib.RootPath = cleanRemotePath(lib.RootPath)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, l := range s.state.Libraries {
		if lib.ID != "" && l.ID == lib.ID {
			lib.AddedAt = l.AddedAt
			s.state.Libraries[i] = lib
			return lib, cloneState(s.state), s.write(stateFile, s.state)
		}
	}
	if lib.ID == "" {
		lib.ID = newID()
	}
	if lib.AddedAt.IsZero() {
		lib.AddedAt = time.Now()
	}
	s.state.Libraries = append(s.state.Libraries, lib)
	return lib, cloneState(s.state), s.write(stateFile, s.state)
}

func (s *Store) RemoveLibrary(id string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	libs := s.state.Libraries[:0:0]
	for _, l := range s.state.Libraries {
		if l.ID != id {
			libs = append(libs, l)
		}
	}
	s.state.Libraries = libs
	return cloneState(s.state), s.write(stateFile, s.state)
}

// MergeLibraries is the library list a device keeps when a sync brings over
// synced, another device's list: synced's libraries in order, then those only
// local has. A local library matches a synced one by ID or by address; the
// synced copy wins but keeps the local ID, which this device's history and
// play IDs name. A sync never removes a library: one deleted on the other
// device stays here until it is deleted here too.
func MergeLibraries(local, synced []RemoteLibrary) []RemoteLibrary {
	out := slices.Clone(synced)
	for _, l := range local {
		i := slices.IndexFunc(out, func(s RemoteLibrary) bool {
			return l.ID != "" && s.ID == l.ID || libraryAddress(s) == libraryAddress(l)
		})
		if i < 0 {
			out = append(out, l)
		} else if l.ID != "" {
			out[i].ID = l.ID
		}
	}
	return out
}

// libraryAddress names the folder and account a library opens.
func libraryAddress(l RemoteLibrary) string {
	kind := l.Kind
	if kind != RemoteWebDAV {
		kind = RemoteOpenList
	}
	base, err := normalizeBaseURL(l.BaseURL)
	if err != nil {
		base = strings.TrimSpace(l.BaseURL)
	}
	return string(kind) + "\n" + base + "\n" + strings.TrimSpace(l.Username) + "\n" + cleanRemotePath(l.RootPath)
}

// SetTMDBKey stores a TMDB v3 API key or v4 read access token (empty clears it).
func (s *Store) SetTMDBKey(key string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.TMDBKey = strings.TrimSpace(key)
	return cloneState(s.state), s.write(stateFile, s.state)
}

func (s *Store) SetDanmakuSource(raw string) (State, error) {
	source := strings.TrimSpace(raw)
	if source != "" && !ValidDanmakuSource(source) {
		return State{}, errors.New("弹幕源地址无效")
	}
	err := s.UpdateWatch(func(d *WatchData) error {
		d.State.DanmakuSource = source
		d.Changes["danmaku"] = time.Now()
		return nil
	})
	return s.LoadState(), err
}

// SetPanCookie persists (or deletes when empty) a unified netdisk cookie so
// switching between T3 subscriptions automatically syncs the user's login.
func (s *Store) SetPanCookie(provider, cookie string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	provider = strings.ToLower(strings.TrimSpace(provider))
	cookie = strings.TrimSpace(cookie)
	if provider == "" {
		return cloneState(s.state), nil
	}
	if cookie == "" {
		delete(s.state.PanCookies, provider)
	} else {
		if s.state.PanCookies == nil {
			s.state.PanCookies = map[string]string{}
		}
		s.state.PanCookies[provider] = cookie
	}
	return cloneState(s.state), s.write(stateFile, s.state)
}

// SetFilterAds stores whether VOD HLS ad segments are filtered.
func (s *Store) SetFilterAds(on bool) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.FilterAds = &on
	return cloneState(s.state), s.write(stateFile, s.state)
}

// SetCompanionConfig persists the optional custom engine directory, Java
// executable path, and external companion HTTP URL.
func (s *Store) SetCompanionConfig(engineDir, javaPath, externalURL string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.CompanionDir = strings.TrimSpace(engineDir)
	s.state.CompanionJavaPath = strings.TrimSpace(javaPath)
	s.state.CompanionURL = strings.TrimSpace(externalURL)
	return cloneState(s.state), s.write(stateFile, s.state)
}

const maxSearchHistory = 30

// AddSearchHistory moves query to the front of State.SearchHistory (max 30).
func (s *Store) AddSearchHistory(query string) (State, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return s.LoadState(), nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.state.SearchHistory)+1)
	out = append(out, q)
	for _, old := range s.state.SearchHistory {
		if !strings.EqualFold(old, q) && len(out) < maxSearchHistory {
			out = append(out, old)
		}
	}
	s.state.SearchHistory = out
	return cloneState(s.state), s.write(stateFile, s.state)
}

// RemoveSearchHistory deletes query from State.SearchHistory.
func (s *Store) RemoveSearchHistory(query string) (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := s.state.SearchHistory[:0:0]
	for _, old := range s.state.SearchHistory {
		if !strings.EqualFold(old, query) {
			out = append(out, old)
		}
	}
	s.state.SearchHistory = out
	return cloneState(s.state), s.write(stateFile, s.state)
}

// ClearSearchHistory removes all saved search history entries.
func (s *Store) ClearSearchHistory() (State, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.state.SearchHistory = nil
	return cloneState(s.state), s.write(stateFile, s.state)
}

// GetSkipRule returns the saved intro/outro skip rule for (siteKey, vodID).
func (s *Store) GetSkipRule(siteKey, vodID string) SkipRule {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.state.SkipRules == nil {
		return SkipRule{}
	}
	return s.state.SkipRules[skipRuleKey(siteKey, vodID)]
}

// SetSkipRule saves (or deletes when both fields are <= 0) a skip rule.
func (s *Store) SetSkipRule(siteKey, vodID string, rule SkipRule) (State, error) {
	if rule.IntroSec < 0 {
		rule.IntroSec = 0
	}
	if rule.OutroSec < 0 {
		rule.OutroSec = 0
	}
	key := skipRuleKey(siteKey, vodID)
	err := s.UpdateWatch(func(d *WatchData) error {
		d.Changes["s:"+key] = time.Now()
		if rule.IntroSec == 0 && rule.OutroSec == 0 {
			delete(d.State.SkipRules, key)
		} else {
			if d.State.SkipRules == nil {
				d.State.SkipRules = map[string]SkipRule{}
			}
			d.State.SkipRules[key] = rule
		}
		return nil
	})
	return s.LoadState(), err
}

func skipRuleKey(siteKey, vodID string) string { return siteKey + ":" + vodID }

// History returns watch history, newest first.
func (s *Store) History() []HistoryEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]HistoryEntry(nil), s.history...)
}

// SaveHistory moves the entry for (SiteKey, VodID) to the front, keeping 200.
// The checkpoint is available immediately. Flush waits for disk persistence.
func (s *Store) SaveHistory(e HistoryEntry) error {
	if e.UpdatedAt.IsZero() {
		e.UpdatedAt = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	i := slices.IndexFunc(s.history, func(h HistoryEntry) bool {
		return h.SiteKey == e.SiteKey && h.VodID == e.VodID
	})
	removed := s.changes[WatchRemovalKey("h", e.SiteKey, e.VodID)]
	if !e.UpdatedAt.After(removed) || i >= 0 && e.UpdatedAt.Before(s.history[i].UpdatedAt) {
		return nil
	}
	if i < 0 {
		if len(s.history) < maxHistory {
			s.history = append(s.history, HistoryEntry{})
		}
		i = min(len(s.history), maxHistory) - 1
	}
	copy(s.history[1:i+1], s.history[:i])
	s.history[0] = e
	if len(s.history) > maxHistory {
		s.history = slices.Delete(s.history, maxHistory, len(s.history))
	}
	if s.dir != "" {
		s.historyDirty = true
		if s.historyTimer == nil {
			s.historyGen++
			gen := s.historyGen
			s.historyTimer = time.AfterFunc(historySaveDelay, func() { _ = s.writeHistory(gen) })
		}
	}
	return nil
}

func (s *Store) RemoveHistory(siteKey, vodID string) error {
	return s.UpdateWatch(func(d *WatchData) error {
		d.Changes[WatchRemovalKey("h", siteKey, vodID)] = time.Now()
		d.History = slices.DeleteFunc(d.History, func(h HistoryEntry) bool {
			return h.SiteKey == siteKey && h.VodID == vodID
		})
		return nil
	})
}

func (s *Store) ClearHistory() error {
	return s.UpdateWatch(func(d *WatchData) error {
		now := time.Now()
		for _, h := range d.History {
			d.Changes[WatchRemovalKey("h", h.SiteKey, h.VodID)] = now
		}
		d.History = []HistoryEntry{}
		return nil
	})
}

func (s *Store) writeHistory(timerGen uint64) error {
	if s.dir == "" {
		return nil
	}
	s.historyWriteMu.Lock()
	defer s.historyWriteMu.Unlock()
	s.mu.Lock()
	if timerGen != 0 && (s.historyTimer == nil || s.historyGen != timerGen) || !s.historyDirty {
		s.mu.Unlock()
		return nil
	}
	if s.historyTimer != nil {
		s.historyTimer.Stop()
		s.historyTimer = nil
	}
	s.historyGen++
	history := slices.Clone(s.history)
	s.historyDirty = false
	baseDir := s.baseDir
	s.mu.Unlock()
	if timerGen != 0 && baseDir != "" {
		if _, err := os.Stat(baseDir); errors.Is(err, os.ErrNotExist) {
			return nil
		}
	}
	if err := s.write(historyFile, history); err != nil {
		s.mu.Lock()
		s.historyDirty = true
		s.mu.Unlock()
		return err
	}
	return nil
}

func (s *Store) LookupHistory(siteKey, vodID string) (HistoryEntry, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := itemKey(siteKey, vodID)
	for _, h := range s.history {
		if itemKey(h.SiteKey, h.VodID) == key {
			return h, true
		}
	}
	return HistoryEntry{}, false
}

// Favorites returns favorites, newest first.
func (s *Store) Favorites() []FavoriteEntry {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]FavoriteEntry(nil), s.favorites...)
}

// ToggleFavorite removes e when present, otherwise adds it to the front. It
// reports whether e is a favorite afterwards.
func (s *Store) ToggleFavorite(e FavoriteEntry) (bool, error) {
	return s.changeFavorite(e, nil)
}

// SetFavorite applies a paired device's explicit choice atomically with
// desktop toggles and WebDAV restores.
func (s *Store) SetFavorite(e FavoriteEntry, enabled bool) error {
	_, err := s.changeFavorite(e, &enabled)
	return err
}

func (s *Store) changeFavorite(e FavoriteEntry, desired *bool) (bool, error) {
	key := itemKey(e.SiteKey, e.VodID)
	removed := false
	err := s.UpdateWatch(func(d *WatchData) error {
		if desired != nil {
			present := slices.ContainsFunc(d.Favorites, func(f FavoriteEntry) bool { return itemKey(f.SiteKey, f.VodID) == key })
			if present == *desired {
				removed = !present
				return nil
			}
		}
		out := d.Favorites[:0]
		for _, f := range d.Favorites {
			if itemKey(f.SiteKey, f.VodID) == key {
				d.Changes[WatchRemovalKey("f", f.SiteKey, f.VodID)] = time.Now()
				removed = true
				continue
			}
			out = append(out, f)
		}
		if !removed {
			if e.AddedAt.IsZero() {
				e.AddedAt = time.Now()
			}
			out = append([]FavoriteEntry{e}, out...)
		}
		d.Favorites = out
		return nil
	})
	if err != nil {
		return removed, err
	}
	return !removed, nil
}

func (s *Store) IsFavorite(siteKey, vodID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := itemKey(siteKey, vodID)
	for _, f := range s.favorites {
		if itemKey(f.SiteKey, f.VodID) == key {
			return true
		}
	}
	return false
}

// FlushHistory commits a checkpoint without rewriting subscription settings.
func (s *Store) FlushHistory() error { return s.writeHistory(0) }

// Flush writes pending history and persists state and favorites.
func (s *Store) Flush() error {
	s.mu.Lock()
	err := errors.Join(s.write(stateFile, s.state), s.write(favoritesFile, s.favorites))
	s.mu.Unlock()
	return errors.Join(err, s.writeHistory(0))
}

// write atomically replaces name in the profile dir. Callers serialize writes to name.
func (s *Store) write(name string, v any) error {
	if s.dir == "" {
		return nil
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if path := filepath.Join(s.dir, name); securestore.IsLogin(path) {
		return securestore.WriteFileNoSync(path, data)
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, name+".*.tmp")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(s.dir, name)); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

func readJSON(path string, v any) {
	if data, err := securestore.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, v)
	}
}

func cloneState(st State) State {
	st.Subscriptions = append([]Subscription(nil), st.Subscriptions...)
	st.Libraries = append([]RemoteLibrary(nil), st.Libraries...)
	st.SearchHistory = append([]string(nil), st.SearchHistory...)
	if st.SkipRules != nil {
		m := make(map[string]SkipRule, len(st.SkipRules))
		for k, v := range st.SkipRules {
			m[k] = v
		}
		st.SkipRules = m
	}
	if st.PanCookies != nil {
		m := make(map[string]string, len(st.PanCookies))
		for k, v := range st.PanCookies {
			m[k] = v
		}
		st.PanCookies = m
	}
	if st.FilterAds != nil {
		on := *st.FilterAds
		st.FilterAds = &on
	}
	return st
}

func itemKey(siteKey, vodID string) string { return siteKey + "\x00" + vodID }

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func subscriptionName(rawURL string) string {
	if isHTTP(rawURL) {
		if u, err := url.Parse(rawURL); err == nil && u.Host != "" {
			return u.Host
		}
	}
	return firstNonEmpty(pathBase(localPath(rawURL)), rawURL)
}
