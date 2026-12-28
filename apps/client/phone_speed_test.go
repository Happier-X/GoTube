package main

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestTransportProfiles(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		open := func() *apiClient {
			c := newAPIClient("https://site.example", "session")
			c.restorePhoneCache(store, "viewer")
			return c
		}
		c := open()
		v := recoveryItem("same")
		c.switchNetwork("wifi")
		start := time.Now()
		time.Sleep(time.Second)
		c.recordStart(v, start, false)
		c.switchNetwork("cellular")
		c.recordStart(v, start, true)
		c.recordStall(v, start)
		if len(c.speeds) != 0 {
			t.Fatal("measurements spanning different networks leaked")
		}
		start = time.Now()
		time.Sleep(2 * time.Second)
		c.switchNetwork("cellular")
		c.recordStart(v, start, false)
		time.Sleep(3 * time.Second)
		c.recordStall(v, start)
		c.switchNetwork("offline")
		c.recordStart(v, start, true)
		c.recordStall(v, time.Now())
		if len(c.speeds) != 0 {
			t.Fatal("offline measurements")
		}
		time.Sleep(time.Second)
		synctest.Wait()
		reopened := open()
		if len(reopened.speeds) != 0 {
			t.Fatal("restored the previous transport without checking")
		}
		for _, client := range []*apiClient{c, reopened} {
			for _, kind := range []string{"wifi", "cellular", "wifi", "vpn"} {
				client.switchNetwork(kind)
				want := map[string]time.Duration{"wifi": time.Second, "cellular": 5 * time.Second, "vpn": unknownStart}[kind]
				if got := client.speeds.cost(v.Source, time.Now()); got != want {
					t.Fatalf("%s: got %v, want %v", kind, got, want)
				}
			}
		}
		time.Sleep(31 * time.Minute)
		c.switchNetwork("wifi")
		if len(c.speeds) != 0 {
			t.Fatal("stale network records")
		}
	})
}

func TestStalledPlaybackRate(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "session")
		a, b := recoveryItem("a"), recoveryItem("b")
		for i := range 4 {
			for _, item := range []searchResult{a, b} {
				c.recordStart(item, time.Now().Add(-time.Second), false)
			}
			if i >= 2 {
				c.recordStall(a, time.Now().Add(-3*time.Second))
			}
		}
		for range 2 {
			c.recordStall(b, time.Now().Add(-3*time.Second))
		}
		if c.speeds.cost("a", time.Now()) <= c.speeds.cost("b", time.Now()) {
			t.Fatal(c.speeds)
		}
		time.Sleep(6 * time.Minute)
		if c.speeds.cost("b", time.Now()) != 2500*time.Millisecond {
			t.Fatal(c.speeds)
		}
		for range 16 {
			c.recordStart(b, time.Now().Add(-time.Second), false)
		}
		if c.speeds.cost("b", time.Now()) != time.Second {
			t.Fatal(c.speeds)
		}
	})
}

func TestRepeatedStallRanking(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "session")
		fast, steady := recoveryItem("fast"), recoveryItem("steady")
		c.recordStart(fast, time.Now().Add(-time.Second), false)
		c.recordStart(steady, time.Now().Add(-2*time.Second), false)
		check := func(first string) {
			t.Helper()
			choices := []searchResult{fast, steady}
			c.speeds.rank(choices)
			if choices[0].Source != first {
				t.Fatal("expected", first, c.speeds)
			}
		}
		check("fast")
		for range 5 {
			c.recordStall(fast, time.Now().Add(-3*time.Second))
		}
		c.recordStart(fast, time.Now().Add(-time.Second), false)
		check("steady")
		if got := c.speeds.cost("fast", time.Now()); got != 10*time.Second {
			t.Fatal("penalty must be bounded", got)
		}
		time.Sleep(5 * time.Minute)
		check("fast")
		time.Sleep(30 * time.Minute)
		c.recordStall(steady, time.Now().Add(-3*time.Second))
		if got := c.speeds.cost("steady", time.Now()); got != unknownStart+3*time.Second {
			t.Fatal("old startup time was reused for a long film", got)
		}
	})
}

func TestPlaybackStallReporting(t *testing.T) {
	now := time.Now()
	var s androidPlaybackStall
	s.reset(now, 0, -1)
	later := now.Add(3 * time.Second)
	if s.reportStall(later, true, false) {
		t.Fatal("startup penalty")
	}
	s.advance(now, time.Second)
	if s.reportStall(later.Add(-time.Millisecond), true, false) || s.reportStall(later, true, true) || s.reportStall(later, false, false) {
		t.Fatal("short pause, seek or unready")
	}
	if !s.reportStall(later, true, false) || s.reportStall(later.Add(time.Second), true, false) {
		t.Fatal("a continuous stall should count once")
	}
	s.advance(later, 2*time.Second)
	s.reset(later, 2*time.Second, 1)
	if s.reportStall(later.Add(4*time.Second), true, false) {
		t.Fatal("interrupted playback")
	}
	s.advance(later, 3*time.Second)
	if !s.reportStall(later.Add(4*time.Second), true, false) {
		t.Fatal("missed new stall after resuming")
	}
}
