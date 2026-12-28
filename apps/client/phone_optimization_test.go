package main

import (
	"fmt"
	"testing"
	"time"
)

func TestIndexedPlanReplacement(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	old := c.installPlanLocked(largePlan(1000))
	next := largePlan(1000)
	next.Revision = "changed"
	next.Sources[999].API = "https://changed.example/api.php/provide/vod"
	p := c.installPlanLocked(next)
	if len(p.byKey) != 1000 || p.site("s999") != &p.Sources[999] || old.site("s999").API == p.site("s999").API || p.site("missing") != nil {
		t.Fatal("index does not reflect validated plan")
	}
}

func TestHotSearchCache(t *testing.T) {
	if searchCacheLimit(0, false) != 48 || searchCacheLimit(512, true) != 24 || searchCacheLimit(256, false) != 72 || searchCacheLimit(512, false) != 96 {
		t.Fatal("memory tiers")
	}
	d := newDirectCatalog()
	p := largePlan(1)
	d.plan = &p
	d.cacheLimit = 24
	s := p.Sources[0]
	key := phoneKey(s.Key, s.cacheIdentity(), "wd", "常用")
	now := time.Now()
	for i := range 23 {
		d.cache[fmt.Sprint(i)] = cmsSnapshot{items: []searchResult{{Title: "普通"}}, until: now.Add(time.Minute)}
	}
	d.cache[key] = cmsSnapshot{items: []searchResult{{Title: "常用"}}, until: now.Add(time.Second)}
	if _, err := d.lookup(t.Context(), &p, s, "wd", "常用", false); err != nil {
		t.Fatal(err)
	}
	_, err := d.finishLookupLocked(t.Context(), &p, s, "wd", "new", false, []searchResult{{Title: "新"}}, nil)
	if err != nil || len(d.cache) != 24 || d.cache[key].hits != 1 {
		t.Fatal("hot result evicted", err)
	}
}

func TestPlaybackProfileCost(t *testing.T) {
	now := time.Now()
	item := searchResult{Source: "a", TypeName: "电影", Remarks: "4K"}
	s := sourceSpeeds{"a": {Start: 2 * time.Second, Updated: now, profile: playbackProfile(item), samples: 2, profileStart: time.Second}}
	if s.playbackCost(item, now) != 1500*time.Millisecond {
		t.Fatal("profile not applied")
	}
	item.TypeName = "电视剧"
	if s.playbackCost(item, now) != 2*time.Second {
		t.Fatal("different type")
	}
	item.TypeName = "电影"
	item.Remarks = "1080P"
	if s.playbackCost(item, now) != 2*time.Second {
		t.Fatal("different quality")
	}
}
