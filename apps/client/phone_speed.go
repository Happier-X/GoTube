package main

import (
	"cmp"
	"context"
	"encoding/json"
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
}
type sourceSpeeds map[string]sourceSpeed

const unknownStart = 3 * time.Second

func (a *app) bindVideoNetwork() {
	c := a.api
	a.preloadWifi = ui.NewSignal(false)
	plugin := mygo.Native(moonAndroidPlugin)
	off := plugin.On("videoNetwork", func(raw []byte) {
		var event struct {
			Kind    string
			Preload bool
		}
		if a.api == c && json.Unmarshal(raw, &event) == nil {
			c.switchNetwork(event.Kind)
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
	return start + time.Duration(v.recentStalls(now))*3*time.Second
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
