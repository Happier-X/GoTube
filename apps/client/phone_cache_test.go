package main

import (
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestPhoneHomeAcrossRestarts(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		open := func(site, user string) *apiClient {
			c := newAPIClient(site, "private-session")
			c.restorePhoneCache(store, user)
			return c
		}
		site := "https://one.example"
		c := open(site, "viewer")
		c.homeFeeds = map[string]homeFeedCache{
			"hotMovies": {entries: []homeHotEntry{{kind: "hotMovies", rec: recommendation{ID: "1", Title: "电影"}}}, saved: time.Now()},
			"hotAnime":  {entries: []homeHotEntry{{kind: "hotAnime", rec: recommendation{ID: "3", Title: "旧数据"}}}, saved: time.Now().Add(-25 * time.Hour)},
		}
		c.savePhoneCache()
		short := searchResult{Source: "migrated", ID: "2", Title: "短剧", SourceName: "短剧源", Episodes: []string{"private-media"}, PlaybackURLs: []string{"private-link"}}
		c.homeFeeds["hotDuanju"] = homeFeedCache{entries: []homeHotEntry{{kind: "duanju", short: short}}, saved: time.Now()}
		c.homeBanners = []homeBanner{{title: "横幅", backdrop: "https://img.example/bg", doubanID: "12"}}
		c.bannerTime = time.Now()
		c.recordStart(recoveryItem("fast"), time.Now().Add(-time.Second), false)
		time.Sleep(time.Second)
		synctest.Wait()
		raw, err := os.ReadFile(c.phoneCache.path)
		if err != nil || strings.Contains(string(raw), "private-") {
			t.Fatal("cache missing or contains private fields", err)
		}
		same := open(site, "viewer")
		if len(same.homeBanners) != 1 || same.homeBanners[0].doubanID != "12" || len(same.homeFeeds["hotMovies"].entries) != 1 || len(same.homeFeeds["hotAnime"].entries) != 0 || len(same.speeds) != 1 {
			t.Fatal("incorrect snapshot", same.homeFeeds)
		}
		s := same.homeFeeds["hotDuanju"].entries[0].short
		if !s.short || s.ID != short.ID || len(s.Episodes) != 1 || s.Episodes[0] != "" || s.Source != short.Source {
			t.Fatal(s)
		}
		for _, other := range []*apiClient{open(site, "other"), open("https://two.example", "viewer")} {
			if len(other.homeBanners)+len(other.homeFeeds)+len(other.speeds) > 0 {
				t.Fatal("crossed scope")
			}
		}
		time.Sleep(15 * time.Minute)
		stale := open(site, "viewer")
		if feed := stale.homeFeeds["hotMovies"]; len(feed.entries) == 0 || time.Since(feed.saved) < 10*time.Minute {
			t.Fatal("stale snapshot must be eligible for refresh")
		}
		time.Sleep(24 * time.Hour)
		expired := open(site, "viewer")
		if len(expired.homeBanners)+len(expired.homeFeeds)+len(expired.speeds) > 0 {
			t.Fatal("expired snapshot")
		}
		if err := os.WriteFile(c.phoneCache.path, []byte("{"), 0600); err != nil {
			t.Fatal(err)
		}
		if len(open(site, "viewer").homeBanners) != 0 {
			t.Fatal("corrupt file")
		}
	})
}

func TestPhoneRanksPlaybackAndRecovery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "token")
		fast, slow := recoveryItem("fast"), recoveryItem("slow")
		fast.Episodes = []string{"ep"}
		slow.Episodes = []string{"ep"}
		slow.Weight = 100
		older := recoveryItem("old")
		older.Year = "2023"
		older.Episodes = []string{"ep"}
		c.recordStart(older, time.Now().Add(-time.Millisecond), false)
		c.recordStart(fast, time.Now().Add(-time.Second), false)
		c.recordStart(slow, time.Now().Add(-5*time.Second), false)
		check := func(want string) {
			t.Helper()
			got, ok := c.speeds.pick([]searchResult{slow, older, fast}, "剧", "2026")
			if !ok || got.Source != want {
				t.Fatal(got)
			}
			choices := androidSourceCandidates(recoveryItem("primary"), 0, []searchResult{older, slow, fast})
			c.speeds.rank(choices)
			if len(choices) != 2 || choices[0].Source != want {
				t.Fatal(choices)
			}
		}
		check("fast")
		if d, ok := c.speeds.catalogWait(fast, "剧", "2026", 0); !ok || d != 0 {
			t.Fatal("fast source unnecessarily delayed")
		}
		for _, v := range []searchResult{older, {Title: "剧 第二季", Year: "2026"}, {Title: "剧", Year: "2026", DoubanID: 82}} {
			if _, ok := c.speeds.catalogWait(v, "剧", "2026", 81); ok {
				t.Fatal("conflicting title accepted", v)
			}
		}
		c.recordStart(fast, time.Now().Add(-time.Second), true)
		check("slow")
		if d, ok := c.speeds.catalogWait(fast, "剧", "2026", 0); !ok || d != 450*time.Millisecond {
			t.Fatal(d, ok)
		}
		time.Sleep(6 * time.Minute)
		check("fast")
		time.Sleep(25 * time.Minute)
		check("slow")
		if d, ok := c.speeds.catalogWait(slow, "剧", "2026", 0); !ok || d != 120*time.Millisecond {
			t.Fatal(d, ok)
		}
		for _, v := range []searchResult{{Source: "live", live: true}, {Source: "short", short: true}, {Source: "directplay"}} {
			c.recordStart(v, time.Now().Add(-time.Second), false)
			if _, ok := c.speeds[v.Source]; ok {
				t.Fatal(v)
			}
		}
	})
}

func TestCatalogPrefilter(t *testing.T) {
	v := recoveryItem("public")
	v.Title = "山海·之间"
	v.DoubanID = 100
	v.Episodes = []string{"ep"}
	if !catalogCandidate(v, "山海之间", 100) || !catalogCandidate(v, "山海", 0) || catalogCandidate(v, "山海之间", 99) || catalogCandidate(v, "新剧", 0) {
		t.Fatal("incorrect catalog candidate")
	}
	v.Episodes = nil
	if catalogCandidate(v, "山海之间", 100) {
		t.Fatal("empty result")
	}
}
