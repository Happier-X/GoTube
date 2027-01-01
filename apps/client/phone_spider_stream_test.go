package main

import (
	"context"
	"strings"
	"testing"
)

func TestSpiderMediaHostOnly(t *testing.T) {
	const local = "http://127.0.0.1:41000/b32b7110-cbbd-4e2c-9de6-cd68844772cf/media.mp4"
	for _, bad := range []string{local + "?x", local + "#x", "http://127.0.0.1:41000/proxy", strings.Replace(local, "127.0.0.1", "192.168.0.1", 1)} {
		if registerSpiderMedia(bad) {
			t.Fatal(bad)
		}
	}
	c := newAPIClient("https://site.example", "tok")
	c.direct = newDirectCatalog()
	site := scanSite("a", "a")
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	c.direct.runSpider = func(ctx context.Context, _ phoneSpider, _, _, _ string) (string, error) {
		return `{"url":"` + local + `","mediaRelay":"` + local + `"}`, nil
	}
	ep := spiderEpisode{"line", "1", site.cacheIdentity()}
	if choices, _ := c.spiderChoices(t.Context(), c.direct.plan, site, ep); len(choices) > 0 || registeredRelay(local) {
		t.Fatal("plugin registered loopback", choices)
	}
	c.direct.runSpider = func(ctx context.Context, _ phoneSpider, _, _, _ string) (string, error) {
		*ctx.Value(spiderMediaKey{}).(*string) = local
		return `{"url":["HD","proxy://do=video"],"header":{"Cookie":"secret"}}`, nil
	}
	item := searchResult{Source: site.Key, Episodes: []string{""}, spiderEpisodes: []spiderEpisode{ep}}
	if err := c.resolvePhoneSpider(t.Context(), &item, 0); err != nil || item.Episodes[0] != local || !registeredRelay(local) || registeredRelay(local+"?x") {
		t.Fatal(err, item.Episodes)
	}
	relayRoots.Lock()
	for i, raw := range relayRoots.urls {
		if raw == local {
			relayRoots.urls[i] = ""
		}
	}
	relayRoots.Unlock()
}
