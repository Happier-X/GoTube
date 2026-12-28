package main

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"math/bits"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// UI-thread only. Short-lived, per-device estimates, never a media probe.
type sourceSpeed struct {
	profile      uint8
	profileStart time.Duration
	samples      uint8
	Updated      time.Time
	Start        time.Duration
	Failed       bool
	Stalls       int
	LastStall    time.Time
	Plays        uint8
	Stalled      uint16
}
type sourceSpeeds map[string]sourceSpeed

const unknownStart = 3 * time.Second

// Only shorten the head start on evidence from the current network.
func (s sourceSpeeds) backupDelay(source string, now time.Time) time.Duration {
	v := s[source]
	if v.Failed && recent(now, v.Updated, 5*time.Minute) {
		return 300 * time.Millisecond
	}
	if v.recentStalls(now) > 0 || v.Plays >= 2 && s.cost(source, now) > unknownStart {
		return 600 * time.Millisecond
	}
	return androidHedgeAfter
}

func (s sourceSpeeds) reliableBackup(source string, now time.Time) bool {
	v := s[source]
	return !v.Failed && v.Start > 0 && v.Plays >= 2 && recent(now, v.Updated, 30*time.Minute) &&
		v.recentStalls(now) == 0 && s.cost(source, now) < unknownStart
}

func searchCacheLimit(memoryMB int, low bool) int {
	switch {
	case low || (memoryMB > 0 && memoryMB <= 128):
		return 24
	case memoryMB >= 384:
		return 96
	case memoryMB >= 256:
		return 72
	default:
		return 48
	}
}

func (a *app) bindVideoNetwork() {
	c := a.api
	a.preloadWifi = ui.NewSignal(false)
	plugin := mygo.Native(moonAndroidPlugin)
	off := plugin.On("videoNetwork", func(raw []byte) {
		var event struct {
			Kind          string
			Preload       bool
			SpiderWorkers int
			MemoryMB      int
			LowMemory     bool
		}
		if a.api == c && json.Unmarshal(raw, &event) == nil {
			c.switchNetwork(event.Kind)
			if d := c.direct; d != nil {
				d.mu.Lock()
				d.cacheLimit = searchCacheLimit(event.MemoryMB, event.LowMemory)
				if event.SpiderWorkers > 0 {
					d.spiderWorkers = min(event.SpiderWorkers, cap(d.spiderSlots))
				}
				d.wifiReady = event.Kind == "wifi" && event.Preload
				c.preparePluginLocked()
				d.mu.Unlock()
			}
			a.setPreloadWifi(event.Kind == "wifi" && event.Preload)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	ui.OnCleanup(mygo.App.OnDidResignActive(func() { c.pauseWarm(true) }))
	ui.OnCleanup(mygo.App.OnDidBecomeActive(func() { c.pauseWarm(false) }))
	ui.OnCleanup(func() { off(); cancel(); c.pauseWarm(true); a.setPreloadWifi(false) })
	go func() {
		defer cancel()
		var ok bool
		_ = plugin.Call(ctx, "watchVideoNetwork", nil, &ok)
	}()
}

func knownTransport(kind string) bool {
	switch kind {
	case "wifi", "cellular", "vpn", "ethernet", "other":
		return true
	}
	return false
}

func (c *apiClient) switchNetwork(kind string) {
	if c.networkKind == kind || (!knownTransport(kind) && kind != "offline") {
		return
	}
	if len(c.speeds) > 0 {
		if c.otherSpeeds == nil {
			c.otherSpeeds = make(map[string]sourceSpeeds)
		}
		c.otherSpeeds[c.networkKind] = c.speeds
	}
	c.networkKind, c.networkSince = kind, time.Now()
	if d := c.direct; d != nil {
		d.mu.Lock()
		d.networkEpoch++
		d.lastLine = spiderLinePreference{}
		clear(d.detailTiming)
		d.mu.Unlock()
	}
	c.speeds = c.otherSpeeds[kind]
	delete(c.otherSpeeds, kind)
	c.speeds.prune(c.networkSince)
	c.syncSearchRanking()
}

// Search workers only read immutable snapshots of the current network's scores.
func (c *apiClient) syncSearchRanking() {
	if d := c.direct; d != nil {
		snapshot := maps.Clone(c.speeds)
		d.mu.Lock()
		d.ranking = snapshot
		d.mu.Unlock()
	}
}

func (v sourceSpeed) recentStalls(now time.Time) int {
	if recent(now, v.LastStall, 5*time.Minute) {
		return max(0, min(3, v.Stalls))
	}
	return 0
}

func (s sourceSpeeds) cost(source string, now time.Time) time.Duration {
	v, ok := s[source]
	if !ok {
		return unknownStart
	}
	if v.Failed && recent(now, v.Updated, 5*time.Minute) {
		return 12 * time.Second
	}
	start := unknownStart
	if !v.Failed && recent(now, v.Updated, 30*time.Minute) {
		start = v.Start
	}
	penalty := time.Duration(v.recentStalls(now)) * 3 * time.Second
	// One bit per successful start. Multiple stalls during a single episode
	// affect the short-term penalty, but count only once in the longer window.
	if v.Plays >= 4 && v.Plays <= 16 && recent(now, v.LastStall, 30*time.Minute) {
		affected := bits.OnesCount16(v.Stalled & uint16((uint32(1)<<v.Plays)-1))
		rate := 6 * time.Second * time.Duration(affected) / time.Duration(v.Plays)
		penalty = min(9*time.Second, penalty/2+rate)
	}
	return start + penalty
}

func (s sourceSpeeds) prune(now time.Time) {
	for k, v := range s {
		if (!recent(now, v.Updated, 30*time.Minute) && v.recentStalls(now) == 0) ||
			(!v.Updated.IsZero() && !v.Failed && (v.Start <= 0 || v.Start > androidRecoveryLimit)) {
			delete(s, k)
		}
	}
	for len(s) > 64 {
		oldest := ""
		for k, v := range s {
			if oldest == "" || v.lastSeen().Before(s[oldest].lastSeen()) {
				oldest = k
			}
		}
		delete(s, oldest)
	}
}

func (v sourceSpeed) lastSeen() time.Time {
	if v.LastStall.After(v.Updated) {
		return v.LastStall
	}
	return v.Updated
}

func (c *apiClient) canMeasure(item searchResult, since time.Time) bool {
	return !since.IsZero() && !since.Before(c.networkSince) && c.networkKind != "offline" &&
		item.Source != "" && item.Source != "directplay" && !item.short && !item.live && !c.scope.special(item.Source)
}

func (c *apiClient) recordStall(item searchResult, since time.Time) {
	if !c.canMeasure(item, since) {
		return
	}
	c.networkTotals().stalls++
	now := time.Now()
	v := c.speeds[item.Source]
	v.Stalls, v.LastStall = min(3, v.recentStalls(now)+1), now
	if v.Plays > 0 && !v.Failed && recent(now, v.Updated, 30*time.Minute) {
		v.Stalled |= 1
	}
	c.storeSpeed(item.Source, v, now)
}

func (c *apiClient) recordStart(item searchResult, started time.Time, failed bool) {
	if !c.canMeasure(item, started) {
		return
	}
	now := time.Now()
	elapsed := now.Sub(started)
	if elapsed <= 0 || elapsed > androidRecoveryLimit {
		return
	}
	prev := c.speeds[item.Source]
	if !recent(now, prev.Updated, 30*time.Minute) || prev.Plays > 16 {
		prev.Plays, prev.Stalled = 0, 0
	}
	if !failed {
		profile := playbackProfile(item)
		if profile != 0 {
			if prev.profile == profile && prev.samples > 0 && recent(now, prev.Updated, 30*time.Minute) {
				prev.profileStart = (prev.profileStart + 2*elapsed) / 3
				prev.samples = min(8, prev.samples+1)
			} else {
				prev.profile, prev.profileStart, prev.samples = profile, elapsed, 1
			}
		} else {
			prev.samples = 0
		}
		prev.Plays = min(16, prev.Plays+1)
		prev.Stalled <<= 1
	}
	if !failed && !prev.Failed && recent(now, prev.Updated, 30*time.Minute) {
		elapsed = (prev.Start + 2*elapsed) / 3
	}
	prev.Updated, prev.Start, prev.Failed = now, elapsed, failed
	c.storeSpeed(item.Source, prev, now)
}

func (c *apiClient) storeSpeed(source string, v sourceSpeed, now time.Time) {
	if c.speeds == nil {
		c.speeds = sourceSpeeds{}
	}
	c.speeds[source] = v
	c.speeds.prune(now)
	c.syncSearchRanking()
	c.savePhoneCache()
}

type detailSample struct {
	at    time.Time
	slow  int
	relay time.Duration
}

// Only shorten the grace period after repeated misses on this network.
func (d *directCatalog) detailDelay(source string, now time.Time) (time.Duration, uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v := d.detailTiming[source]
	if recent(now, v.at, 5*time.Minute) && v.slow >= 2 {
		// Preserve the direct lead for fast relays, but overlap up to
		// 200 ms more work when the relay itself is consistently slow.
		extra := max(time.Duration(0), v.relay-300*time.Millisecond)
		return 350*time.Millisecond - min(extra/2, 200*time.Millisecond), d.networkEpoch
	}
	return cmsHeadStart, d.networkEpoch
}

func (d *directCatalog) noteRelay(source string, epoch uint64, started time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	v, ok := d.detailTiming[source]
	if !ok || epoch != d.networkEpoch || v.at.After(started) || started.IsZero() {
		return
	}
	elapsed := min(time.Since(started), 2*time.Second)
	if elapsed <= 0 {
		return
	}
	if v.relay == 0 {
		v.relay = elapsed
	} else {
		v.relay = (2*v.relay + elapsed) / 3
	}
	d.detailTiming[source] = v
}

func (d *directCatalog) noteDetail(source string, epoch uint64, start time.Time, miss bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.networkEpoch != epoch {
		return
	}
	if !miss && time.Since(start) < cmsHeadStart {
		delete(d.detailTiming, source)
		return
	}
	if !miss {
		return
	}
	if d.detailTiming == nil {
		d.detailTiming = make(map[string]detailSample)
	}
	now := time.Now()
	v := d.detailTiming[source]
	if !recent(now, v.at, 5*time.Minute) {
		v = detailSample{}
	}
	if len(d.detailTiming) >= 64 && v.at.IsZero() {
		var oldest string
		for k, s := range d.detailTiming {
			if oldest == "" || s.at.Before(d.detailTiming[oldest].at) {
				oldest = k
			}
		}
		delete(d.detailTiming, oldest)
	}
	v.at, v.slow = now, min(v.slow+1, 2)
	d.detailTiming[source] = v
}

// Only use explicit catalogue hints, never guess quality from a media URL.
func playbackProfile(item searchResult) uint8 {
	var kind uint8
	switch {
	case strings.Contains(item.TypeName, "电影"):
		kind = 1
	case strings.Contains(item.TypeName, "动漫"):
		kind = 2
	case strings.Contains(item.TypeName, "综艺"):
		kind = 3
	case strings.Contains(item.TypeName, "剧"):
		kind = 4
	case strings.Contains(item.TypeName, "纪录"):
		kind = 5
	}
	q := strings.ToUpper(item.Remarks)
	switch {
	case strings.Contains(q, "4K"), strings.Contains(q, "2160P"):
		kind += 8
	case strings.Contains(q, "1080P"):
		kind += 16
	case strings.Contains(q, "720P"):
		kind += 24
	}
	return kind
}

func (s sourceSpeeds) playbackCost(item searchResult, now time.Time) time.Duration {
	cost := s.cost(item.Source, now)
	v := s[item.Source]
	if v.samples >= 2 && !v.Failed && recent(now, v.Updated, 30*time.Minute) && v.profile == playbackProfile(item) {
		// Keep the full stall penalty and bound the influence of a small sample.
		return cost + max(-500*time.Millisecond, min(500*time.Millisecond, (v.profileStart-v.Start)/2))
	}
	return cost
}

func (s sourceSpeeds) rank(items []searchResult) {
	if len(s) == 0 {
		return
	}
	now := time.Now()
	slices.SortStableFunc(items, func(a, b searchResult) int {
		return cmp.Compare(s.playbackCost(a, now), s.playbackCost(b, now))
	})
}
