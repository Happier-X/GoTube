package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestBiliGuardExcludesRelatedVideos(t *testing.T) {
	d := newDirectCatalog()
	site := scanSite("a", "a")
	site.Plugin.Spider = "BiliGuard"
	p := &cmsPlan{Version: 2, Sources: []cmsSite{site}}
	d.plan = p
	for _, label := range []string{"相关视频", "相关推荐", "其他视频"} {
		d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
			return `{"list":[{"vod_id":"1","vod_name":"几何","vod_play_from":"正片$$$` + label + `","vod_play_url":"1$a#2$b$$$1$x#2$y#3$z"}]}`, nil
		}
		rows, err := d.spiderList(t.Context(), site, p, "ids", "1")
		if err != nil || len(rows) != 1 || len(rows[0].spiderEpisodes) != 2 || rows[0].spiderEpisodes[0].id != "a" {
			t.Fatal(label, rows, err)
		}
		if _, ok := rows[0].spiderRoute(0, 1); ok {
			t.Fatal("recommendation used as backup")
		}
	}
}

func TestSpiderPrimaryEpisodeCoverage(t *testing.T) {
	d := newDirectCatalog()
	site := scanSite("a", "a")
	p := &cmsPlan{Version: 2, Sources: []cmsSite{site}}
	d.plan = p
	for _, tc := range []struct {
		flags, play, first, backup string
	}{
		{"a$$$b", "1$a1#2$a2#3$a3$$$EP02$b2#EP01$b1#3$b3#03$b3d#第4集 预告$preview", "a1", "b1"},
		{"a$$$b", "EP01$a1#第１話$a1d#EP2$a2$$$1$b1#2$b2", "b1", ""},
		{"a$$$预告片", "1$a1#2$a2$$$1$t1#2$t2#3$t3", "a1", ""},
		{"花絮$$$b", "1$t1#2$t2#3$t3$$$1$b1#2$b2", "b1", ""},
		{"a$$$b", "正片$movie$$$预告片$preview#花絮$extra", "movie", ""},
		{"a$$$b", "1$a1#2$a2$$$第1集$b1#第2集$b2#第3集预告$extra", "a1", "b1"},
		{"a$$$b", "1$a1#2$a2$$$第1集$b1#第2集$b2#EP03【预告】$extra", "a1", "b1"},
		{"a$$$b", "正片$movie$$$预告犯$other#下$part2", "other", ""},
		{"a$$$b", "1$a1#2$a2$$$S01E01$b1#S02E01$b2#S02E02$b3", "b1", ""},
		{"a$$$b", "1$a1#2$a2$$$2$b2#1$b1#3$b3", "b2", "a2"},
		{"a$$$b", "1$a1#2$a2$$$2$b2#1$b1", "a1", "b1"},
		{"a$$$b", "正片$a$$$上$part1#下$part2", "part1", ""},
		{"预告片", "预告片$only", "only", ""},
	} {
		d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
			return `{"vod_id":"1","vod_name":"剧","vod_play_from":"` + tc.flags + `","vod_play_url":"` + tc.play + `"}`, nil
		}
		rows, err := d.spiderList(t.Context(), site, p, "ids", "1")
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %v", tc.play, err)
		}
		primary, _ := rows[0].spiderRoute(0, 0)
		backup, _ := rows[0].spiderRoute(0, 1)
		if primary.id != tc.first || backup.id != tc.backup {
			t.Errorf("%s %s: primary %q backup %q", tc.flags, tc.play, primary.id, backup.id)
		}
	}
}

func TestPhoneBonusPickerLabels(t *testing.T) {
	d := searchResult{EpisodeTitles: []string{"第2集", "第2集预告", "EP02 花絮", "02【试看】", "预告 https://cdn.example/private"}}
	for i, want := range []string{"2", "预告2", "花絮02", "试看02", "预告"} {
		if got := compactEpisode(&d, i); got != want {
			t.Errorf("slot %d: got %q, want %q", i, got, want)
		}
	}
}

func TestPhoneBonusLineFallback(t *testing.T) {
	d := newDirectCatalog()
	site := scanSite("b", "b")
	p := &cmsPlan{Version: 2, Sources: []cmsSite{site}}
	d.plan = p
	from := recoveryItem("a")
	from.Episodes = []string{"https://pan.quark.cn/s/demo"}
	from.EpisodeTitles = []string{"EP01"}
	for _, flag := range []string{"预告片", "花絮", "【试看】", "Trailer:private"} {
		d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
			return `{"vod_id":"1","vod_name":"剧","vod_play_from":"` + flag + `","vod_play_url":"1$token"}`, nil
		}
		items, err := d.spiderList(t.Context(), site, p, "ids", "1")
		if err != nil || len(items) != 1 {
			t.Fatal(err)
		}
		v := cmsVideo{From: flag, Play: "1$https://cdn.example/clip.mp4"}
		xml := cmsVideo{Lines: []cmsLine{{Flag: flag, Play: v.Play}}}
		for _, item := range []searchResult{items[0], v.result(site), xml.result(site)} {
			if !hasPlaybackEpisode(item, 0) || sourceEpisodeIndex(from, item, 0) >= 0 || sourceEpisodeIndex(item, from, 0) >= 0 {
				t.Errorf("line %q treated as full episode: %v", flag, item.EpisodeTitles)
			}
			if strings.Contains(rawEpisode(&item, 0), "private") {
				t.Fatal("exposed plugin flag")
			}
		}
		if items[0].spiderEpisodes[0].flag != flag || items[0].spiderEpisodes[0].id != "token" {
			t.Fatal("changed plugin inputs")
		}
	}
}

func TestPhoneCMSPrimaryEpisodeCoverage(t *testing.T) {
	const main = "1$https://cdn.example/a1#2$https://cdn.example/a2"
	for _, tc := range []struct{ flag, line string }{
		{"b", "EP02$https://cdn.example/b2#EP01$https://cdn.example/b1#第１集$https://cdn.example/dup"},
		{"预告片", "1$https://cdn.example/b1#2$https://cdn.example/b2#3$https://cdn.example/b3"},
		{"b", "1$https://cdn.example/b1#2$https://cdn.example/b2#预告片$https://cdn.example/extra"},
	} {
		v := cmsVideo{From: "a$$$" + tc.flag, Play: main + "$$$" + tc.line}
		got := v.result(cmsSite{})
		if len(got.Episodes) != 2 || got.Episodes[0] != "https://cdn.example/a1" {
			t.Errorf("%s: %v", tc.flag, got.Episodes)
		}
	}
}

func TestPhoneCMSXMLLineCoverage(t *testing.T) {
	data := []byte(`<rss><list><video><id>7</id><name>剧</name><dl>
		<dd flag="预告片"><![CDATA[1$https://cdn.example/t1#2$https://cdn.example/t2#3$https://cdn.example/t3]]></dd>
		<dd flag="hls"><![CDATA[第2集$https://cdn.example/two?sig=a%2Bb&v=2#第1集$https://cdn.example/one]]></dd>
		</dl></video></list></rss>`)
	rows, _, err := decodeCMS(data)
	if err != nil || len(rows) != 1 {
		t.Fatal(err, rows)
	}
	got := rows[0].result(cmsSite{})
	if len(got.Episodes) != 2 || got.Episodes[0] != "https://cdn.example/two?sig=a%2Bb&v=2" || got.EpisodeTitles[0] != "第2集" {
		t.Fatal(got.Episodes, got.EpisodeTitles)
	}
}

func TestPhoneMixedLabelsKeepRealEpisode(t *testing.T) {
	d := newDirectCatalog()
	site := scanSite("a", "a")
	p := &cmsPlan{Version: 2, Sources: []cmsSite{site}}
	d.plan = p
	d.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		return `{"vod_id":"1","vod_name":"剧","vod_play_from":"a","vod_play_url":"预告$preview#unknown#第2集$two#第1集$one"}`, nil
	}
	rows, err := d.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	v := cmsVideo{ID: "1", Title: "剧", Play: "预告$https://cdn.example/preview#https://cdn.example/unknown#第2集$https://cdn.example/two#第1集$https://cdn.example/one"}
	from := searchResult{routeEpisode: "EP02"}
	for _, item := range []searchResult{rows[0], v.result(cmsSite{Key: "test"})} {
		if got := sourceEpisodeIndex(from, item, 1); got != 2 {
			t.Errorf("switch picked %d for %v", got, item.EpisodeTitles)
		}
		if got := historyEpisodeLabel(&item, 1); got != "" || strings.Contains(playbackIdentityQuery(item, 1), "episodeLabel=") {
			t.Errorf("synthetic label used as provider number: %q", got)
		}
		if compactEpisode(&item, 1) != "2" {
			t.Error("missing display fallback")
		}
		record := libraryEntry{playRecord: playRecord{Index: 2, EpisodeLabel: "EP02", PlayTime: 76, SaveTime: 1}}
		if got := (*episodeHistory)(nil).reconcile(&item, record); got.Index != 3 || got.PlayTime != 76 {
			t.Errorf("resume %v: %d at %v", item.EpisodeTitles, got.Index, got.PlayTime)
		}
	}
}

func TestPhoneUnnamedCMSRetainsSlots(t *testing.T) {
	v := cmsVideo{ID: "1", Title: "剧", Play: "https://cdn.example/one#https://cdn.example/two"}
	item := v.result(cmsSite{Key: "a"})
	if len(item.EpisodeTitles) != 0 || compactEpisode(&item, 1) != "2" || episodeLabel(&item, 1) != "第 2 集" {
		t.Fatal(item.EpisodeTitles)
	}
	record := libraryEntry{playRecord: playRecord{Index: 2, EpisodeLabel: "2", PlayTime: 76, SaveTime: 1}}
	if got := (*episodeHistory)(nil).reconcile(&item, record); got.Index != 2 || got.PlayTime != 76 {
		t.Fatal("lost older positional resume", got)
	}
}

func TestPluginSearchTracksWorkerLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := newAPIClient("https://site.example", "test")
		d := newDirectCatalog()
		c.direct = d
		p := &cmsPlan{Version: 2}
		for _, suffix := range "abcdef0" {
			p.Sources = append(p.Sources, cmsSite{Key: "tb_jar_" + strings.Repeat(string(suffix), 20), Plugin: &phoneSpider{Spider: "Test", Jar: "https://cdn.example/test.jar", SHA256: strings.Repeat("a", 64)}})
		}
		d.plan = p
		d.spiderWorkers = 3
		started := make(chan struct{}, 7)
		release := make(chan struct{}, 7)
		d.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
			started <- struct{}{}
			select {
			case <-release:
				return `{"list":[]}`, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- c.hybridSearch(ctx, p, "电影", false, false, false, func([]searchResult) {}) }()
		step := func(limit, finish, want int) {
			t.Helper()
			d.mu.Lock()
			d.spiderWorkers = limit
			d.mu.Unlock()
			for range finish {
				release <- struct{}{}
			}
			synctest.Wait()
			if len(started) != want {
				t.Fatalf("limit %d: started %d, want %d", limit, len(started), want)
			}
		}
		step(3, 0, 3)
		step(1, 2, 3)
		step(1, 1, 4)
		step(3, 1, 7)
		step(3, 3, 7)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestPhoneSpiderFlow(t *testing.T) {
	for _, kind := range []string{"jar", "js", "drpy"} {
		t.Run(kind, func(t *testing.T) { testPhoneSpiderFlow(t, kind) })
	}
}

func TestWarmPluginOnlyRecentStableAndPinned(t *testing.T) {
	d := newDirectCatalog()
	now := time.Now()
	d.expires = now.Add(time.Minute)
	d.plan = &cmsPlan{}
	d.ranking = sourceSpeeds{}
	for i, suffix := range []string{"a", "b", "c", "d"} {
		key := "tb_jar_" + strings.Repeat(suffix, 20)
		plugin := &phoneSpider{Spider: "Test", Jar: "https://cdn.example/plugin.jar", SHA256: strings.Repeat("a", 64)}
		if i == 3 {
			plugin.DevicePin = true
			plugin.pinSite = "https://owner.example"
			plugin.SHA256 = ""
		}
		d.plan.Sources = append(d.plan.Sources, cmsSite{Key: key, Plugin: plugin})
		speed := sourceSpeed{Updated: now.Add(time.Duration(i-4) * time.Minute), Start: time.Second, Failed: i == 1}
		if i == 2 {
			speed.LastStall = now
			speed.Stalls = 1
		}
		d.ranking[key] = speed
	}
	if d.warmCandidate(now) != nil {
		t.Fatal("metered network")
	}
	d.wifiReady = true
	if d.warmCandidate(now) != &d.plan.Sources[0] {
		t.Fatal("wrong warm candidate")
	}
	key := d.plan.Sources[1].Key
	d.ranking[key] = sourceSpeed{Start: 2 * time.Second, Updated: now}
	if d.warmCandidate(now) != &d.plan.Sources[0] {
		t.Fatal("recent but slow")
	}
	d.ranking[key] = sourceSpeed{Start: 1200 * time.Millisecond, Updated: now, Plays: 8}
	if d.warmCandidate(now) != &d.plan.Sources[1] {
		t.Fatal("frequent stable source ignored")
	}
	d.ranking[key] = sourceSpeed{Start: 1200 * time.Millisecond, Updated: now, Plays: 8, Stalled: 7, LastStall: now.Add(-6 * time.Minute)}
	if d.warmCandidate(now) != &d.plan.Sources[0] {
		t.Fatal("ignored stall rate")
	}
	d.preparedPlugin = true
	if d.warmCandidate(now) != nil {
		t.Fatal("duplicate warmup")
	}
}

func TestSpiderBackupMatchesOnlyUniqueEpisode(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct, c.playbackSettings = d, &deviceStore{dir: t.TempDir()}
	if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	site := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: &phoneSpider{Spider: "Example", Jar: "https://cdn.example/test.jar", SHA256: strings.Repeat("a", 64)}}
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	var calls []string
	denied := false
	d.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" {
			return `{"list":[{"vod_id":"1","vod_name":"剧","vod_play_from":"a$$$b","vod_play_url":"第1集$one#第2集$two#第3集$three#missing#第5集$five$$$EP02$alt2#EP01$alt1#3$dup#03$dup2#4$alt4"}]}`, nil
		}
		calls = append(calls, flag+value)
		if denied {
			return "", spiderIssue("denied")
		}
		if flag == "a" {
			return `{"parse":1}`, nil
		}
		return `{"url":"https://media.example/ok.mp4"}`, nil
	}
	list, err := d.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	item := list[0]
	if err := c.resolvePhoneSpider(t.Context(), &item, 0); err != nil || strings.Join(calls, ",") != "aone,balt1" || item.Episodes[0] != "https://media.example/ok.mp4" {
		t.Fatal(err, calls)
	}
	for _, i := range []int{2, 3, 4, 1} {
		denied = i == 1
		calls = nil
		if err := c.resolvePhoneSpider(t.Context(), &item, i); err == nil || len(calls) != 1 {
			t.Fatal(i, calls)
		}
	}
}

func TestSpiderPlayerFailureRecoversSameEpisode(t *testing.T) {
	h := newRecoveryHarness(t, func(*http.Request) (*http.Response, error) {
		t.Error("unexpected server lookup")
		return updateResponse(500, ""), nil
	})
	c := h.client
	d := newDirectCatalog()
	c.direct, c.playbackSettings = d, &deviceStore{dir: t.TempDir()}
	if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	site := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: &phoneSpider{Spider: "Example", Jar: "https://cdn.example/test.jar", SHA256: strings.Repeat("a", 64)}}
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	var calls []string
	d.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" {
			return `{"list":[{"vod_id":"1","vod_name":"剧","vod_year":"2026","vod_play_from":"a$$$b$$$b$$$c$$$d","vod_play_url":"1$a1#2$a2$$$EP02$b2$$$EP02$b2$$$第2集$c2$$$2$d2"}]}`, nil
		}
		calls = append(calls, value)
		if value == "c2" {
			return `{"url":"https://media.example/good.mp4"}`, nil
		}
		return `{"url":"https://media.example/bad.mp4#` + flag + `"}`, nil
	}
	list, err := d.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	item := list[0]
	if err := c.resolvePhoneSpider(t.Context(), &item, 1); err != nil {
		t.Fatal(err)
	}
	h.original, h.identity = item, item
	h.pending = map[string]bool{}
	h.tried = map[string]bool{}
	h.media = map[string]bool{}
	h.searched = true
	h.mount(androidResolved{detail: item, media: item.Episodes[1]}, false, time.Now())
	h.failed(item, "播放器无法打开")
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.view.media != "https://media.example/good.mp4" || strings.Join(calls, ",") != "a2,b2,c2" || h.position != 76 || !strings.Contains(item.Episodes[1], "bad.mp4") {
		t.Fatal(calls, h.view, h.position)
	}
	h.failed(*h.view.detail, "再次失败")
	if !h.view.failed || len(calls) != 3 {
		t.Fatal("line retry loop")
	}
}

func TestConfirmedLineFollowsSeries(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct, c.playbackSettings = d, &deviceStore{dir: t.TempDir()}
	if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	site := scanSite("a", "a")
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	var calls []string
	d.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" {
			return `{"list":[{"vod_id":"1","vod_name":"剧","vod_play_from":"a$$$b$$$c","vod_play_url":"1$a1#2$a2$$$1$b1#2$b2$$$2$c2#1$c1"}]}`, nil
		}
		calls = append(calls, value)
		if value == "a1" || value == "b1" {
			return `{"parse":1}`, nil
		}
		return `{"url":"https://media.example/` + value + `.mp4"}`, nil
	}
	list, err := d.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	play := func(index int, want string) searchResult {
		t.Helper()
		item := cloneCMS(list)[0]
		calls = nil
		if err := c.resolvePhoneSpider(t.Context(), &item, index); err != nil || strings.Join(calls, ",") != want {
			t.Fatal(err, calls, want)
		}
		return item
	}
	first := play(0, "a1,b1,c1")
	play(1, "a2") // address alone is not a successful playback
	d.rememberLine(&first, 0, true)
	second := play(1, "c2")
	calls = nil
	if err := c.resolveSpiderRoutes(t.Context(), &second, 1, second.spiderNext, nil); err != nil || strings.Join(calls, ",") != "a2" {
		t.Fatal(err, calls)
	}
	list[0].ID = "another"
	play(1, "a2")
	list[0].ID = "1"
	d.rememberLine(&first, 0, false)
	play(1, "a2")
	d.rememberLine(&first, 0, true)
	d.lastLine.at = time.Now().Add(-31 * time.Minute)
	play(1, "a2")
	d.rememberLine(&first, 0, true)
	c.switchNetwork("cellular")
	d.rememberLine(&first, 0, true)
	play(1, "a2")
}

func TestSpiderLongSeriesSharesConfig(t *testing.T) {
	d := newDirectCatalog()
	site := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: &phoneSpider{Spider: "Example", Ext: strings.Repeat("x", 8192)}}
	p := &cmsPlan{Sources: []cmsSite{site}}
	d.plan = p
	pin := site.cacheIdentity()
	item := searchResult{ID: "1", Title: "长剧"}
	for range 800 {
		item.Episodes = append(item.Episodes, "tvbox-local:1")
		item.spiderEpisodes = append(item.spiderEpisodes, spiderEpisode{"a", "id", pin})
		for i := range item.spiderBackup {
			item.spiderBackup[i] = append(item.spiderBackup[i], spiderEpisode{"b", "other", pin})
		}
	}
	save := func() {
		if _, err := d.finishLookupLocked(t.Context(), p, site, "ids", "series", false, []searchResult{item}, nil); err != nil {
			t.Fatal(err)
		}
	}
	save()
	if len(d.cache["series"].items) != 1 {
		t.Fatal("shared configuration counted per episode")
	}
	item.spiderBackup[1][0].id = strings.Repeat("y", 256<<10)
	save()
	if _, ok := d.cache["series"]; ok {
		t.Fatal("oversized episode list cached")
	}
	site.Plugin.Ext += "changed"
	if pin == site.cacheIdentity() {
		t.Fatal("changed plugin reused an old fingerprint")
	}
}

func TestSpiderPlaybackWhileSearchSlotsBusy(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	d := newDirectCatalog()
	c.direct, c.playbackSettings = d, &deviceStore{dir: t.TempDir()}
	if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	site := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: &phoneSpider{
		Spider: "Example", Jar: "https://cdn.example/test.jar", SHA256: strings.Repeat("a", 64),
	}}
	plan := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	if plan == nil {
		t.Fatal("plan rejected")
	}
	ctx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	search, cancel := context.WithCancel(ctx)
	defer cancel()
	started := make(chan struct{}, 2)
	done := make(chan struct{}, 2)
	details, plays := 0, 0
	d.runSpider = func(work context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		switch op {
		case "search":
			started <- struct{}{}
			<-work.Done()
			return "", work.Err()
		case "detail":
			details++
			return `{"list":[{"vod_id":"1","vod_name":"剧","vod_year":"2026","vod_play_url":"1$first#2$second","vod_play_from":"line"}]}`, nil
		case "play":
			plays++
			return `{"parse":0,"url":"https://media.example/` + value + `.mp4"}`, nil
		}
		return "", errSpider
	}
	for range cap(d.spiderSlots) {
		go func() {
			defer func() { done <- struct{}{} }()
			_, _ = d.invokeSpider(search, plan, site, "search", "剧", "")
		}()
	}
	for range cap(d.spiderSlots) {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("search did not start")
		}
	}
	item := searchResult{Source: site.Key, ID: "1", Title: "剧", Year: "2026"}
	preload, stopPreload := context.WithTimeout(ctx, 30*time.Millisecond)
	if _, ok := c.preloadDetail(preload, item, 0); ok || preload.Err() != context.DeadlineExceeded || details != 0 {
		t.Fatal("preload used the reserved playback slot")
	}
	stopPreload()
	for i, index := range []int{0, 1, 1} {
		got, err := c.episodeDetails(ctx, item, index)
		want := []string{"first", "second", "second"}[i]
		if err != nil || got.Episodes[index] != "https://media.example/"+want+".mp4" || plays != i+1 || details != []int{1, 1, 2}[i] {
			t.Fatal(i, err, details, plays, got.Episodes)
		}
		if i == 0 {
			mismatch := item
			mismatch.Year = "2025"
			if _, ok := c.takeSearchEpisode(mismatch, 1); ok {
				t.Fatal("reused a different series")
			}
		}
	}
	if len(d.spiderSlots) != cap(d.spiderSlots) {
		t.Fatal("search interrupted")
	}
	cancel()
	for range cap(d.spiderSlots) {
		<-done
	}
}

func testPhoneSpiderFlow(t *testing.T, kind string) {
	c := newAPIClient("https://site.example", "token")
	c.direct = newDirectCatalog()
	store := &deviceStore{dir: t.TempDir()}
	c.playbackSettings = store
	if !c.spiderEnabled() {
		t.Fatal("expected automatic spider enablement")
	}
	key := "tb_" + kind + "_0123456789abcdefabcd"
	jar := "https://plugin.example/provider.jar"
	name, engine := "Demo", ""
	if kind != "jar" {
		name, engine = kind, kind
		jar = "https://plugin.example/provider.js"
	}
	calls := 0
	const legacyJS = "module.exports = {}"
	pin := strings.Repeat("a", 64)
	if kind == "js" {
		pin = fmt.Sprintf("%x", sha256.Sum256([]byte(legacyJS)))
	}
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/api/search/plan" || r.URL.Query().Get("spider") != "1" || r.URL.Query().Get("js") != "1" {
			t.Error("server received a phone-only query", r.URL)
			return updateResponse(500, ""), nil
		}
		return updateResponse(200, `{"version":1,"server":false,"sources":[{"key":"`+key+`","name":"本地","api":"","plugin":{"jar":"`+jar+`","sha256":"`+pin+`","hosts":["media.example"],"engine":"`+engine+`","spider":"`+name+`","ext":"test"}}]}`), nil
	})
	c.direct.runSpider = func(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
		if op == "module" && kind == "js" {
			return legacyJS, nil
		}
		calls++
		if p.Spider != name || p.Engine != engine || p.Ext != "test" || p.Jar != jar {
			t.Error(p)
		}
		switch op {
		case "search":
			if value != "电影" {
				t.Error(value)
			}
			return `{"list":[{"vod_id":"x/1","vod_name":"电影"}]}`, nil
		case "detail":
			if value != "x/1" {
				t.Error(value)
			}
			return `{"list":[{"vod_id":"x/1","vod_name":"电影","vod_play_url":"单集$X$$$上$A#下$B","vod_play_from":"a$$$b"}]}`, nil
		case "play":
			if value != "B" || flag != "b" {
				t.Error(flag, value)
			}
			return `{"parse":0,"url":"https://media.example/b.mp4"}`, nil
		}
		return "", errSpider
	}
	hits, err := c.searchScopedOptions(t.Context(), "电影", false, false, false)
	if err != nil || len(hits) != 1 || hits[0].Source != key || len(hits[0].Episodes) > 0 {
		t.Fatal(err, hits)
	}
	detail, err := c.detail(t.Context(), key, hits[0].ID, false)
	if err != nil || len(detail.Episodes) != 2 || detail.EpisodeTitles[1] != "下" || calls != 2 {
		t.Fatal(err, detail, calls)
	}
	ready, err := c.episodeDetails(t.Context(), detail, 1)
	if err != nil || calls != 3 || ready.Episodes[1] != "https://media.example/b.mp4" || detail.Episodes[1] == ready.Episodes[1] {
		t.Fatal(err, calls, ready)
	}
	c.direct.runSpider = func(context.Context, phoneSpider, string, string, string) (string, error) {
		return `{"parse":1,"url":"https://media.example/page"}`, nil
	}
	if c.resolveTVBoxEpisode(t.Context(), &detail, 1) == nil {
		t.Fatal("accepted secondary parsing")
	}
	c.resetSpiderPlan()
	if c.resolveTVBoxEpisode(t.Context(), &detail, 1) == nil {
		t.Fatal("resolved plugin without current plan")
	}
}

func TestSpiderDevicePinAutoEnabledForCurrentSite(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	store := &deviceStore{dir: t.TempDir()}
	c.playbackSettings = store
	p := &phoneSpider{Spider: "Test", Jar: "https://example.org/plugin.jar", DevicePin: true}
	plan := cmsPlan{Version: 1, Sources: []cmsSite{{Key: "tb_jar_0123456789abcdefabcd", Plugin: p}}}
	for _, legacy := range []string{"", "https://other.example", c.base} {
		_ = store.saveSettings(settings{TrustedSpiderSite: "https://other.example", DevicePinSite: legacy})
		if !strings.Contains(c.spiderParams(), "devicePin=1") || c.installPlanLocked(plan) == nil {
			t.Fatalf("device pin not auto-enabled for legacy %q", legacy)
		}
	}
	if p.pinSite != c.base {
		t.Fatal("missing local scope")
	}
	p.SHA256 = strings.Repeat("b", 64)
	if c.installPlanLocked(plan) != nil {
		t.Fatal("accepted conflicting pin modes")
	}
}

func TestSpiderPlanRejectsUnsafeRules(t *testing.T) {
	c := newAPIClient("https://site.example", "token")
	c.direct = newDirectCatalog()
	store := &deviceStore{dir: t.TempDir()}
	c.playbackSettings = store
	p := &phoneSpider{Spider: "Test", Jar: "https://example.org/plugin.jar", SHA256: strings.Repeat("b", 64), Hosts: []string{"media.example"}}
	site := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: p}
	if !site.validSpider() {
		t.Fatal("valid plugin rejected")
	}
	plan := cmsPlan{Version: 1, Sources: []cmsSite{site}}
	if c.installPlanLocked(plan) == nil {
		t.Fatal("valid plugin rejected on default auto-enabled client")
	}
	for _, bad := range []string{"https://127.0.0.1/a", "http://example.org/a", "https://x:y@example.org/a", "https://example.org/a?token=bad", "https://a.internal/a"} {
		q := *p
		q.Jar = bad
		site.Plugin = &q
		if site.validSpider() {
			t.Fatal(bad)
		}
	}
}

func TestPhoneSpiderStatusAndRetry(t *testing.T) {
	c := newAPIClient("https://site.example", "token")
	d := newDirectCatalog()
	c.direct, c.playbackSettings = d, &deviceStore{dir: t.TempDir()}
	if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	s := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Name: "本地示例", Plugin: &phoneSpider{
		Spider: "Example", SiteKey: "原站", Jar: "https://example.org/plugin.jar", SHA256: strings.Repeat("a", 64), Ext: "private-parameter",
	}}
	plan := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{s}})
	if plan == nil {
		t.Fatal("plan rejected")
	}
	calls := 0
	failure := error(nil)
	d.runSpider = func(_ context.Context, rule phoneSpider, op, value, flag string) (string, error) {
		calls++
		if rule.SiteKey != "原站" || len(d.slots) != 0 {
			t.Fatal("wrong site or CMS queue occupied")
		}
		return `{"list":[]}`, failure
	}
	lookup := func(refresh bool) error {
		_, err := d.lookup(t.Context(), plan, s, "wd", "private-query", refresh)
		return err
	}
	for _, issue := range []error{spiderIssue("busy"), spiderIssue("loading"), context.Canceled, spiderIssue("download")} {
		failure = issue
		if err := lookup(false); err != issue || len(d.cooldown) != 0 {
			t.Fatal(err, d.cooldown)
		}
	}
	failure = spiderIssue("class")
	if lookup(false) != failure || lookup(false) != failure || calls != 5 {
		t.Fatal("failure reason lost", calls)
	}
	status := c.spiderSummary()
	if !strings.Contains(status, "本地示例") || !strings.Contains(status, "爬虫类") || strings.Contains(status, "private") {
		t.Fatal(status)
	}
	failure = nil
	if err := lookup(true); err != nil || !strings.Contains(c.spiderSummary(), "调用成功") {
		t.Fatal(err, c.spiderSummary())
	}
	c.resetSpiderPlan()
	if lookup(false) != errSpider || calls != 6 || len(d.spiderStatus) != 0 {
		t.Fatal("stale plan used after reset")
	}
}

func TestPlaybackOptionsHideSpiderControls(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	if err := store.saveSettings(settings{TrustedSpiderSite: "", DisableDirectCMS: true}); err != nil {
		t.Fatal(err)
	}
	c := newAPIClient("https://site.example", "token")
	c.direct = newDirectCatalog()
	c.playbackSettings = store
	if !c.spiderEnabled() || !c.directEnabled() {
		t.Fatal("spider and direct must be enabled without user consent")
	}
	a := &app{store: store, api: c}
	tt := newTestUI(t, func() { a.playbackOptions(true) }, 390, 844)
	defer tt.Close()
	for _, text := range tt.Texts() {
		if strings.Contains(text, "片源直连") || strings.Contains(text, "TVBox 本地爬虫") || strings.Contains(text, "信任此站点") {
			t.Fatal("unexpected spider control visible:", text)
		}
	}
	if err := tt.Click("TVBox 本地爬虫 · 开"); err == nil {
		t.Fatal("spider toggle button still present")
	}
}

func TestRemotePluginOnlyUsesAuthorizedPlanKey(t *testing.T) {
	c := newAPIClient("https://site.example", "test")
	c.direct = newDirectCatalog()
	allowed := scanSite("a", "a")
	blocked := scanSite("b", "a")
	calls := 0
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != "/api/source-detail" || r.URL.Query().Get("source") != allowed.Key || r.URL.Query().Get("id") != "123" {
			t.Error("unexpected remote detail", r.URL.Path)
		}
		return updateResponse(200, "{\"id\":\"123\",\"title\":\"电影\",\"episodes\":[\"https://cdn.example/a.mp4\"]}"), nil
	})
	p := cmsPlan{Version: 2, Server: true, ServerPlugins: []string{allowed.Key}}
	if c.installPlanLocked(p) == nil {
		t.Fatal("rejected remote-only plan")
	}
	if _, err := c.fastDetail(t.Context(), blocked.Key, "private", true, 0); err != errSpider || calls != 0 {
		t.Fatal(err, calls)
	}
	if d, err := c.fastDetail(t.Context(), allowed.Key, "123", true, 0); err != nil || calls != 1 || d.ID != "123" {
		t.Fatal(d, err, calls)
	}
	p.Sources = []cmsSite{allowed}
	p.Total = 1
	if c.installPlanLocked(p) != nil {
		t.Fatal("accepted conflicting routes")
	}
}
func TestSpiderQualityRecoveryWithoutBackupLine(t *testing.T) {
	h := newRecoveryHarness(t, func(*http.Request) (*http.Response, error) {
		t.Error("unexpected server lookup")
		return updateResponse(500, ""), nil
	})
	c := h.client
	d := newDirectCatalog()
	c.direct, c.playbackSettings = d, &deviceStore{dir: t.TempDir()}
	if err := c.playbackSettings.saveSettings(settings{TrustedSpiderSite: c.base}); err != nil {
		t.Fatal(err)
	}
	site := cmsSite{Key: "tb_jar_0123456789abcdefabcd", Plugin: &phoneSpider{Spider: "Example", Jar: "https://cdn.example/test.jar", SHA256: strings.Repeat("a", 64)}}
	p := c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{site}})
	var calls []string
	d.runSpider = func(ctx context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "detail" {
			return `{"vod_id":"1","vod_name":"剧","vod_year":"2026","vod_play_from":"a","vod_play_url":"1$a1#2$a2"}`, nil
		}
		calls = append(calls, value)
		return `{"data":{"url":["https://127.0.0.1/no.mp4","https://media.example/bad.mp4","https://media.example/bad.mp4#dup","https://media.example/good.mp4"]}}`, nil
	}
	list, err := d.spiderList(t.Context(), site, p, "ids", "1")
	if err != nil || len(list) != 1 {
		t.Fatal(err)
	}
	item := list[0]
	if err := c.resolvePhoneSpider(t.Context(), &item, 1); err != nil {
		t.Fatal(err)
	}
	if item.spiderQuality.available(0) || !item.spiderQuality.available(1) {
		t.Fatal("quality not scoped to episode")
	}
	if list[0].Episodes[1] != "tvbox-local:1" {
		t.Errorf("plugin resolved into the original list: %s", list[0].Episodes[1])
	}
	h.original, h.identity = item, item
	h.pending = map[string]bool{}
	h.tried = map[string]bool{}
	h.media = map[string]bool{}
	h.searched = true
	h.mount(androidResolved{detail: item, media: item.Episodes[1]}, false, time.Now())
	h.failed(item, "播放器无法打开")
	h.until(t, time.Second, func() bool { return h.view.detail != nil || h.view.failed })
	if h.view.media != "https://media.example/good.mp4" || strings.Join(calls, ",") != "a2" || h.position != 76 || !strings.Contains(item.Episodes[1], "bad.mp4") {
		t.Fatal(calls, h.view, h.position)
	}
	h.failed(*h.view.detail, "再次失败")
	if !h.view.failed || len(calls) != 1 {
		t.Fatal("line retry loop")
	}
}
