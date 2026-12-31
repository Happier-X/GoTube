package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestCMSPlayerFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newRecoveryHarness(t, nil)
		site := cmsSite{Key: "a", API: "https://site.example/vod"}
		h.client.direct = &directCatalog{plan: &cmsPlan{Sources: []cmsSite{site}}}
		d := cmsVideo{ID: "1", Title: "剧", Year: "2026", Play: "1$https://a.example/1.mp4#2$https://a.example/2.mp4$$$2$https://b.example/2.mp4"}.result(site)
		h.pending, h.tried, h.media = map[string]bool{}, map[string]bool{}, map[string]bool{}
		h.searched = true
		h.failed(d, "test")
		h.until(t, time.Second, func() bool { return h.view.media != "" || h.view.failed })
		if h.view.media != "https://b.example/2.mp4" || h.index != 1 || h.position != 76 {
			t.Fatalf("wrong playback: %+v", h.view)
		}
		h.client.direct.plan = &cmsPlan{}
		if h.client.cmsBackupAllowed(d) {
			t.Fatal("removed site can still retry")
		}
	})
}

func TestTVBoxPlaybackIdentity(t *testing.T) {
	base := searchResult{Title: "星海", Year: "2025", DoubanID: 1}
	for _, v := range []struct {
		title, year string
		id          int64
		want        bool
	}{
		{"星海【4K】", "2025", 1, true}, {"星海 国语版 1080P", "2025", 1, true},
		{"星海【4K】", "1999", 1, false}, {"星海【4K】", "2025", 2, false},
		{"星海（第二季）", "2025", 1, false}, {"星海【预告】", "2025", 1, false},
	} {
		other := searchResult{Title: v.title, Year: v.year, DoubanID: v.id}
		if sameAndroidTitle(base, other) != v.want {
			t.Errorf("unexpected match: %+v", v)
		}
	}
}

func TestMyTVGroupOrder(t *testing.T) {
	rows := []searchResult{
		{Title: "寻找星海", Year: "2025"},
		{Title: "星海【第二季】", Year: "2025"},
		{Title: "星海【预告】", Year: "2025"},
		{Title: "星海", Year: "1999"},
		{Title: "星海【4K】", Year: "2025", Source: "a"},
		{Title: "星海 国语版 1080P", Year: "2025", Source: "b"},
		{Title: "星海（归来）", Year: "2025"},
	}
	groups := aggregateSearchGroups(rows)
	sortSearchGroups(groups, "星海", defaultOrder)
	if len(groups) != 6 || len(groups[0].items) != 2 || groups[1].items[0].Year != "1999" || groups[5].items[0].Title != "寻找星海" {
		t.Fatalf("wrong groups: %v", groups)
	}
	sortSearchGroups(groups, "星海", oldestFirst)
	if groups[0].items[0].Year != "1999" {
		t.Fatal("manual sort overridden")
	}
}

func TestCMSBackupEpisodeRecovery(t *testing.T) {
	v := cmsVideo{ID: "x", Title: "星海", From: "主线$$$预告$$$倒序$$$重复$$$备用",
		Play: "第1集$https://a.example/1.mp4#第2集$https://a.example/2.mp4$$$第1集$https://bad.example/trailer.mp4$$$EP02$https://b.example/2.mp4#EP01$https://b.example/1.mp4$$$1$https://bad.example/1.mp4#1$https://bad.example/2.mp4$$$1$https://c.example/1.mp4"}
	d := v.result(cmsSite{Key: "test"})
	if len(d.cmsBackup[0]) != 2 || d.cmsBackup[0][0].url != "https://b.example/1.mp4" || d.cmsBackup[0][1].url != "https://c.example/1.mp4" || len(d.cmsBackup[1]) != 1 || d.cmsBackup[1][0].url != "https://b.example/2.mp4" {
		t.Fatalf("routes: %v", d.cmsBackup)
	}
	c := &apiClient{base: "https://site.example"}
	next := cloneCMS([]searchResult{d})[0]
	if err := c.resolveCMSBackup(context.Background(), &next, 0, map[string]bool{"https://b.example/1.mp4": true}); err != nil || next.Episodes[0] != "https://c.example/1.mp4" || next.Episodes[1] != d.Episodes[1] {
		t.Fatalf("failed recovery %v %v", err, next.Episodes)
	}
	if len(d.cmsBackup[0]) != 2 || d.Episodes[0] != "https://a.example/1.mp4" {
		t.Fatal("changed cache")
	}
	if c.resolveCMSBackup(context.Background(), &next, 0, nil) == nil {
		t.Fatal("repeated failed line")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if c.resolveCMSBackup(ctx, &next, 1, nil) != context.Canceled {
		t.Fatal("ignored cancellation")
	}
}
