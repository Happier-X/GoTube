package main

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"math/bits"
	"slices"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

// UI-thread only. Short-lived, per-device estimates, never a media probe.
type sourceSpeed struct {
	Updated   time.Time
	Start     time.Duration
	Failed    bool
	Stalls    int
	LastStall time.Time
	Plays     uint8
	Stalled   uint16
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

func (a *app) bindVideoNetwork() {
	c := a.api
	a.preloadWifi = ui.NewSignal(false)
	plugin := mygo.Native(moonAndroidPlugin)
	off := plugin.On("videoNetwork", func(raw []byte) {
		var event struct {
			Kind          string
			Preload       bool
			SpiderWorkers int
		}
		if a.api == c && json.Unmarshal(raw, &event) == nil {
			c.switchNetwork(event.Kind)
			if d := c.direct; d != nil {
				d.mu.Lock()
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
	ui.OnCleanup(func() { off(); cancel(); a.setPreloadWifi(false) })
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

func (s sourceSpeeds) rank(items []searchResult) {
	if len(s) == 0 {
		return
	}
	now := time.Now()
	slices.SortStableFunc(items, func(a, b searchResult) int {
		return cmp.Compare(s.cost(a.Source, now), s.cost(b.Source, now))
	})
}
