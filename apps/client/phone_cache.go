package main

import (
	"encoding/json"
	"io"
	"maps"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxPhoneCache = 512 << 10

// Keep only presentation metadata, never the per-episode media URLs.
type cachedCard struct {
	recommendation
	Source, SourceName, Remarks string
	Episodes                    int
}
type cachedShelf struct {
	Saved time.Time
	Cards []cachedCard
}
type cachedBanner struct {
	Title, Year, Backdrop, Poster, DoubanID, Overview, Meta string
}
type phoneSnapshot struct {
	Shelves    map[string]cachedShelf
	Banners    []cachedBanner
	BannerTime time.Time
	Speeds     sourceSpeeds
	Profiles   map[string]sourceSpeeds
}
type phoneCache struct {
	path    string
	mu      sync.Mutex
	pending *phoneSnapshot
}

func recent(now, saved time.Time, lifetime time.Duration) bool {
	return !saved.After(now) && now.Sub(saved) < lifetime
}

func (c *apiClient) restorePhoneCache(store sessionStore, user string) {
	d, ok := store.(*deviceStore)
	if !ok || d.dir == "" || user == "" || c.base == "" || c.phoneCache != nil {
		return
	}
	c.phoneCache = &phoneCache{path: filepath.Join(d.dir, "home-v1-"+phoneKey(c.base, user)+".json")}
	f, err := os.Open(c.phoneCache.path)
	if err != nil {
		return
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxPhoneCache+1))
	var snapshot phoneSnapshot
	if err != nil || len(b) > maxPhoneCache || json.Unmarshal(b, &snapshot) != nil {
		return
	}
	now := time.Now()
	c.speeds = snapshot.Speeds
	c.speeds.prune(now)
	c.syncSearchRanking()
	c.otherSpeeds = make(map[string]sourceSpeeds)
	for kind, speeds := range snapshot.Profiles {
		if knownTransport(kind) {
			speeds.prune(now)
			c.otherSpeeds[kind] = speeds
		}
	}
	if recent(now, snapshot.BannerTime, 24*time.Hour) {
		for _, v := range snapshot.Banners[:min(20, len(snapshot.Banners))] {
			if v.Title != "" && isAllowedPlaybackURL(v.Backdrop) {
				c.homeBanners = append(c.homeBanners, homeBanner{v.Title, v.Year, v.Backdrop, v.Poster, v.DoubanID, v.Overview, v.Meta})
			}
		}
		c.bannerTime = snapshot.BannerTime
	}
	c.homeFeeds = make(map[string]homeFeedCache)
	for _, section := range androidHomeSections {
		shelf := snapshot.Shelves[section.id]
		if !recent(now, shelf.Saved, 24*time.Hour) {
			continue
		}
		feed := homeFeedCache{saved: shelf.Saved}
		for _, v := range shelf.Cards[:min(12, len(shelf.Cards))] {
			if v.Title == "" || v.ID == "" {
				continue
			}
			entry := homeHotEntry{kind: section.id, rec: v.recommendation}
			if section.id == "hotDuanju" {
				if v.Source == "" || v.Source == shortDramaSource {
					continue
				}
				entry = homeHotEntry{kind: "duanju", short: searchResult{short: true, Source: v.Source, SourceName: v.SourceName, ID: v.ID, Title: v.Title, Year: v.Year, Poster: v.Poster, Remarks: v.Remarks, Episodes: make([]string, min(1000, max(0, v.Episodes)))}}
			}
			feed.entries = append(feed.entries, entry)
		}
		if len(feed.entries) > 0 {
			c.homeFeeds[section.id] = feed
		}
	}
}

// Capture immutable values on the UI thread. Batch the parallel homepage
// responses into one atomic write without serializing JSON on that thread.
func (c *apiClient) savePhoneCache() {
	cache := c.phoneCache
	if cache == nil {
		return
	}
	s := &phoneSnapshot{Shelves: map[string]cachedShelf{}, BannerTime: c.bannerTime, Profiles: map[string]sourceSpeeds{}}
	saveSpeeds := func(kind string, speeds sourceSpeeds) {
		if kind == "" {
			s.Speeds = maps.Clone(speeds)
		} else if knownTransport(kind) {
			s.Profiles[kind] = maps.Clone(speeds)
		}
	}
	for kind, speeds := range c.otherSpeeds {
		saveSpeeds(kind, speeds)
	}
	saveSpeeds(c.networkKind, c.speeds)
	for _, v := range c.homeBanners[:min(20, len(c.homeBanners))] {
		s.Banners = append(s.Banners, cachedBanner{v.title, v.year, v.backdrop, v.poster, v.doubanID, v.overview, v.meta})
	}
	for id, feed := range c.homeFeeds {
		shelf := cachedShelf{Saved: feed.saved}
		for _, v := range feed.entries[:min(12, len(feed.entries))] {
			card := cachedCard{recommendation: v.rec}
			if v.kind == "duanju" {
				d := v.short
				card = cachedCard{recommendation: recommendation{ID: d.ID, Title: d.Title, Poster: d.Poster, Year: d.Year}, Source: d.Source, SourceName: d.SourceName, Remarks: d.Remarks, Episodes: len(d.Episodes)}
			}
			shelf.Cards = append(shelf.Cards, card)
		}
		s.Shelves[id] = shelf
	}
	cache.mu.Lock()
	if cache.pending == nil {
		time.AfterFunc(250*time.Millisecond, cache.flush)
	}
	cache.pending = s
	cache.mu.Unlock()
}

func (cache *phoneCache) flush() {
	cache.mu.Lock()
	s := cache.pending
	cache.mu.Unlock()
	if s == nil {
		return
	}
	if b, err := json.Marshal(s); err == nil && len(b) <= maxPhoneCache {
		_ = writePhoneFile(cache.path, b)
	}
	cache.mu.Lock()
	if cache.pending != s {
		time.AfterFunc(250*time.Millisecond, cache.flush)
	} else {
		cache.pending = nil
	}
	cache.mu.Unlock()
}
