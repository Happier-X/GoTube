package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
)

type phoneSpider struct {
	Engine    string `json:"engine,omitempty"`
	Jar       string `json:"jar"`
	SHA256    string `json:"sha256"`
	DevicePin bool   `json:"devicePin,omitempty"`
	pinSite   string
	localJar  bool     // Set only by the Android local subscription reader, never by server JSON.
	Spider    string   `json:"spider"`
	SiteKey   string   `json:"siteKey"`
	Ext       string   `json:"ext"`
	Hosts     []string `json:"hosts"`
}
type spiderEpisode struct{ flag, id, pin string }
type spiderRunner func(context.Context, phoneSpider, string, string, string) (string, error)

var (
	spiderKey    = regexp.MustCompile("^tb_(jar|drpy|js)_[a-f0-9]{20}$")
	spiderClass  = regexp.MustCompile("^[A-Za-z_][A-Za-z0-9_]{0,95}$")
	spiderDigest = regexp.MustCompile("^[a-f0-9]{64}$")
	spiderDomain = regexp.MustCompile("^[a-z0-9.-]{1,245}[.][a-z]{2,}$")
	errSpider    = errors.New("手机 TVBox 插件不可用，请检查插件版本、网络权限或更换片源")
)

func (c *apiClient) spiderEnabled() bool {
	return strings.HasPrefix(c.base, "https://") && c.directEnabled()
}

func (c *apiClient) devicePinsEnabled() bool {
	return c.spiderEnabled() && !c.direct.desktop
}

func (c *apiClient) spiderParams() string {
	if c.devicePinsEnabled() {
		return "spider=1&js=1&devicePin=1"
	}
	return "spider=1&js=1"
}

func (c *apiClient) resetSpiderPlan() {
	if d := c.direct; d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.stopWarmLocked()
		d.cancelLookupsLocked()
		d.plan = nil
		d.lastLine = spiderLinePreference{}
		d.expires = time.Time{}
		clear(d.cache)
		clear(d.cooldown)
		clear(d.spiderStatus)
		clear(d.scripts)
	}
}

func (s cmsSite) validSpider() bool {
	p := s.Plugin
	if p == nil || !spiderKey.MatchString(s.Key) || s.API != "" || !spiderClass.MatchString(p.Spider) ||
		len(p.Hosts) > 12 || len(p.SiteKey) > 1024 || len(p.Ext) > 16384 || len(p.Jar) > 4096 {
		return false
	}
	if p.DevicePin {
		if p.SHA256 != "" || p.pinSite == "" {
			return false
		}
	} else if !spiderDigest.MatchString(p.SHA256) {
		return false
	}
	kind := "jar"
	if p.Engine != "" {
		if (p.Engine != "drpy" && p.Engine != "js") || p.Spider != p.Engine {
			return false
		}
		kind = p.Engine
	}
	if !strings.HasPrefix(s.Key, "tb_"+kind+"_") {
		return false
	}
	u, err := url.Parse(p.Jar)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" || !spiderDomain.MatchString(u.Hostname()) {
		return false
	}
	for _, host := range append([]string{u.Hostname()}, p.Hosts...) {
		if !spiderDomain.MatchString(host) || strings.Contains(host, "..") || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") || strings.HasSuffix(host, ".localhost") {
			return false
		}
	}
	return true
}

func (s cmsSite) cacheIdentity() string {
	if s.Plugin != nil {
		// An old episode must not be handed to a replacement rule.
		return phoneKey(s.Plugin, s.Plugin.pinSite)
	}
	return s.API
}

// Only fixed codes cross the diagnostic boundary. Never show a plugin's
// exception text, URLs, query, initialization data or episode identifiers.
type spiderIssue string

func (issue spiderIssue) nativeFailure() bool {
	return issue == "native" || issue == "native_cache" || issue == "abi"
}

func (issue spiderIssue) Error() string {
	switch issue {
	case "android":
		return "需要 Android 10 或更高版本"
	case "download":
		return "插件下载失败，请检查网络或插件地址"
	case "digest":
		return "插件指纹不符，已拦截，请联系站长重新审核"
	case "script":
		return "JS 规则不兼容，请检查规则格式或改用独立运行服务"
	case "archive":
		return "插件包损坏或缺少 Android DEX"
	case "class":
		return "找不到对应的爬虫类，请检查站点配置"
	case "library":
		return "插件依赖与当前手机环境不兼容"
	case "native_cache":
		return "Guard 原生库加载失败，插件进程无法写入缓存"
	case "native":
		return "Guard 原生库未能在插件进程中加载"
	case "abi":
		return "插件原生库与当前安卓进程的 CPU 架构不匹配"
	case "init":
		return "此片源的插件未能启动，请换用其他片源"
	case "process":
		return "插件隔离进程未启动或意外退出"
	case "denied":
		return "插件联网请求被拦截，请核对授权域名"
	case "call":
		return "插件执行失败"
	case "reply":
		return "插件返回了无法识别的数据"
	case "loading":
		return "插件正在准备，请稍后重试"
	case "busy":
		return "手机正在处理其他插件，请稍后重试"
	case "timeout":
		return "插件响应超时，请稍后重试"
	case "play":
		return "该线路需要额外解析或未返回可用的 HTTPS 视频地址"
	}
	return errSpider.Error()
}

func retrySpider(err error) bool {
	switch err {
	case context.Canceled, context.DeadlineExceeded, spiderIssue("loading"), spiderIssue("busy"), spiderIssue("timeout"), spiderIssue("download"), spiderIssue("process"):
		return true
	}
	return false
}

type spiderReport struct {
	identity string
	issue    error
}

func (d *directCatalog) recordSpiderLocked(s cmsSite, err error) {
	if d.spiderStatus == nil {
		d.spiderStatus = make(map[string]spiderReport)
	}
	d.spiderStatus[s.Key] = spiderReport{identity: s.cacheIdentity(), issue: err}
}

func (c *apiClient) sourceAvailabilityHint() string {
	if c.direct == nil {
		return ""
	}
	if !strings.HasPrefix(c.base, "https://") {
		return "当前站点未使用 HTTPS，部分手机插件源未参与搜索。"
	}
	return ""
}

func (c *apiClient) spiderSummary() string {
	if !c.spiderEnabled() {
		return "当前站点暂不支持手机插件"
	}
	d := c.direct
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.plan == nil {
		return "暂无片源配置，请先搜索一次影片"
	}
	var rows []string
	for _, site := range d.plan.Sources {
		if site.Plugin == nil {
			continue
		}
		state := "尚未使用"
		if report, ok := d.spiderStatus[site.Key]; ok && report.identity == site.cacheIdentity() {
			state = "上次调用成功"
			if report.issue != nil {
				state = errSpider.Error()
				if issue, ok := report.issue.(spiderIssue); ok {
					state = issue.Error()
				}
			}
		}
		rows = append(rows, truncateRunes(site.Name, 28)+" · "+state)
	}
	if len(rows) == 0 {
		return "当前账号没有可用的手机插件源"
	}
	return strings.Join(rows, "\n")
}

type spiderPreloadKey struct{}
type spiderDetailIDKey struct{}

func (d *directCatalog) warmCandidate(now time.Time) *cmsSite {
	if d.warmPaused || !d.wifiReady || d.preparedPlugin || d.warmAttempts >= 2 || recent(now, d.lastWarm, 30*time.Second) || d.plan == nil || !now.Before(d.expires) {
		return nil
	}
	var best *cmsSite
	var bestCost time.Duration
	if d.warmedDigest != "" && d.spiderWorkers < 3 {
		return nil
	}
	// Only sources with measured starts can qualify. The ranking is capped
	// at 64 entries even when a subscription contains thousands of sites.
	for key, v := range d.ranking {
		s := d.plan.site(key)
		if s == nil {
			continue
		}
		if d.warmedDigest != "" && (s.Plugin == nil || s.Plugin.SHA256 == d.warmedDigest || v.Plays < 3 || d.ranking.cost(s.Key, now) >= unknownStart) {
			continue
		}
		if s.Plugin == nil || s.Plugin.DevicePin || v.Failed || v.Start <= 0 || v.recentStalls(now) > 0 || !recent(now, v.Updated, 30*time.Minute) || !s.validSpider() {
			continue
		}
		// Give frequent, recent sources a bounded advantage without hiding stalls.
		agePenalty := now.Sub(v.Updated) / (time.Minute / (50 * time.Millisecond))
		usageBonus := time.Duration(min(v.Plays, 8)) * 100 * time.Millisecond
		cost := d.ranking.cost(s.Key, now) + agePenalty - usageBonus
		if best == nil || cost < bestCost || cost == bestCost && s.Key < best.Key {
			best, bestCost = s, cost
		}
	}
	return best
}

func (d *directCatalog) stopWarmLocked() {
	if d.warmTimer != nil {
		d.warmTimer.Stop()
		d.warmTimer = nil
	}
	if d.stopWarm != nil {
		d.stopWarm()
	}
}

func (c *apiClient) pauseWarm(paused bool) {
	if d := c.direct; d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.warmPaused = paused
		if paused {
			d.stopWarmLocked()
		} else {
			c.preparePluginLocked()
		}
	}
}

// The second slot is for a transient retry or a frequent, independent
// plugin when the phone has spare capacity. Never run warmups in parallel.
// No plugin code or title search is executed during preparation.
func (c *apiClient) preparePluginLocked() {
	d := c.direct
	if !d.wifiReady || d.warmPaused {
		d.stopWarmLocked()
		return
	}
	if d.preparedPlugin || d.warmAttempts >= 2 {
		return
	}
	if d.warmAttempts == 1 {
		if wait := time.Until(d.lastWarm.Add(30 * time.Second)); wait > 0 {
			if d.warmTimer == nil {
				var timer *time.Timer
				timer = time.AfterFunc(wait, func() {
					d.mu.Lock()
					defer d.mu.Unlock()
					if d.warmTimer != timer {
						return
					}
					d.warmTimer = nil
					if len(d.spiderPlayback) == 0 && len(d.spiderSlots) == 0 {
						c.preparePluginLocked()
					}
				})
				d.warmTimer = timer
			}
			return
		}
	}
	site := d.warmCandidate(time.Now())
	if site == nil || !c.spiderEnabled() || !c.playbackSettings.loadSettings().NextEpisodePreCache {
		return
	}
	plan := d.plan
	d.preparedPlugin = true
	d.warmAttempts++
	d.lastWarm = time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	d.stopWarm = cancel
	go func() {
		defer cancel()
		d.mu.Lock()
		current := d.plan == plan && d.wifiReady && !d.warmPaused
		d.mu.Unlock()
		err := context.Canceled
		if current && c.spiderEnabled() && c.playbackSettings.loadSettings().NextEpisodePreCache {
			_, err = d.invokeSpider(ctx, plan, *site, "warm", "", "")
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.stopWarm = nil
		if err == nil && d.plan == plan && ctx.Err() == nil {
			d.warmedDigest = site.Plugin.SHA256
		}
		if err == nil || retrySpider(err) {
			d.preparedPlugin = false
			if d.plan == plan && d.warmAttempts == 1 {
				c.preparePluginLocked()
			}
		}
	}()
}

func foregroundSpider(ctx context.Context, op string) bool {
	return (op == "detail" || op == "play") && ctx.Value(spiderPreloadKey{}) == nil
}

type spiderSessionKey struct{}
type spiderMediaKey struct{}

var spiderMediaPath = regexp.MustCompile(`^/[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}/media\.mp4$`)

// Only called for the separate host field. Plugin JSON never registers URLs.
func registerSpiderMedia(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !spiderMediaPath.MatchString(u.Path) {
		return false
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port < 1024 || raw != "http://127.0.0.1:"+strconv.Itoa(int(port))+u.Path {
		return false
	}
	relayRoots.Lock()
	defer relayRoots.Unlock()
	i := relayRoots.next
	relayRoots.urls[i], relayRoots.variants[i], relayRoots.originals[i] = raw, nil, ""
	relayRoots.next = (i + 1) % len(relayRoots.urls)
	return true
}

func (c *apiClient) bindSpiderMedia(plan *cmsPlan, raw string) bool {
	if raw == "" || !registerSpiderMedia(raw) {
		return false
	}
	if runtime.GOOS == "android" {
		go c.watchSpiderMedia(plan, raw)
	}
	return true
}

// Playback outlives the resolution context. Drop the exact URL when Android
// retires it, or revoke the binding when the user leaves this source plan.
func (c *apiClient) watchSpiderMedia(p *cmsPlan, raw string) {
	tick := time.NewTicker(15 * time.Second)
	defer tick.Stop()
	until := time.Now().Add(4 * time.Hour)
	for now := range tick.C {
		c.direct.mu.Lock()
		current := p == nil || c.direct.plan == p
		c.direct.mu.Unlock()
		revoke := !current || !c.directEnabled() || (p != nil && !c.spiderEnabled()) || !registeredRelay(raw) || !now.Before(until)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		var active bool
		err := mygo.Native(moonAndroidPlugin).Call(ctx, "tvBoxSpiderMedia", map[string]any{"url": raw, "revoke": revoke}, &active)
		cancel()
		if revoke || err != nil || !active {
			break
		}
	}
	relayRoots.Lock()
	defer relayRoots.Unlock()
	for i, u := range relayRoots.urls {
		if u == raw {
			relayRoots.urls[i] = ""
			relayRoots.variants[i] = nil
		}
	}
}

func (d *directCatalog) nativeSpider(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
	var result struct {
		Data, Issue string
		MediaRelay  string
		Workers     int
	}
	budget := int64(22000)
	if until, ok := ctx.Deadline(); ok {
		budget = time.Until(until).Milliseconds() - 200
		if budget <= 0 {
			return "", spiderIssue("busy")
		}
	}
	args := map[string]any{
		"plugin": p, "op": op, "value": value, "flag": flag, "budget": budget, "pinSite": p.pinSite,
		"foreground":      foregroundSpider(ctx, op),
		"subscriptionJar": p.localJar,
	}
	if key, ok := ctx.Value(spiderSessionKey{}).(string); ok && p.Engine == "" {
		args["session"] = key
	}
	if id, ok := ctx.Value(spiderDetailIDKey{}).(string); ok && op == "play" && p.Engine == "" {
		args["detailId"] = id
	}
	err := mygo.Native(moonAndroidPlugin).Call(ctx, "tvBoxSpider", args, &result)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", spiderIssue("process")
	}
	// Thermal and power-saving limits can change without a network event.
	if result.Workers > 0 {
		d.mu.Lock()
		d.spiderWorkers = min(result.Workers, cap(d.spiderSlots))
		d.mu.Unlock()
	}
	if result.Issue != "" {
		return "", spiderIssue(result.Issue)
	}
	limit := 512 << 10
	if op == "module" {
		limit = 1 << 20
	}
	if len(result.Data) == 0 || len(result.Data) > limit {
		return "", spiderIssue("reply")
	}
	if dst, ok := ctx.Value(spiderMediaKey{}).(*string); ok && op == "play" && p.Engine == "" {
		*dst = result.MediaRelay
	}
	return result.Data, nil
}
func (d *directCatalog) invokeSpider(ctx context.Context, p *cmsPlan, s cmsSite, op, value, flag string) (string, error) {
	if !s.validSpider() || len(value) > 8192 || len(flag) > 512 {
		return "", errSpider
	}
	// Keep user playback independent of searches and next-episode preloads.
	slots := d.spiderSlots
	if foregroundSpider(ctx, op) {
		slots = d.spiderPlayback
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case slots <- struct{}{}:
	}
	defer func() { <-slots }()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	// Trust or the active source plan may have changed while waiting for a slot.
	scan, _ := ctx.Value(pluginScanKey{}).(pluginFailures)
	if op != "search" {
		scan = nil
	}
	key := s.Plugin.artifactKey()
	d.mu.Lock()
	current := p != nil && d.plan == p
	failure := scan[key]
	guard := key.engine == "" && strings.HasSuffix(s.Plugin.Spider, "Guard")
	// Keep a failed shared boot from flooding background searches. Direct
	// requests can still probe a different provider in the same archive.
	if failure := d.nativeFailures[key]; current && guard && op == "search" && failure != "" {
		d.mu.Unlock()
		return "", failure
	}
	d.mu.Unlock()
	if !current {
		return "", errSpider
	}
	if failure != "" {
		return "", failure
	}
	var data string
	var err error
	if d.desktop && d.engine.fullDrpy(*s.Plugin) {
		data, err = d.engine.invokeDrpy(ctx, *s.Plugin, op, value, flag)
	} else if s.Plugin.Engine == "js" || d.desktop && s.Plugin.Engine == "drpy" {
		data, err = d.runManagedScript(ctx, p, s, op, value, flag)
	} else if d.desktop {
		data, err = d.engine.invoke(ctx, *s.Plugin, op, value, flag)
	} else {
		if s.Plugin.Engine == "" && p.generation != 0 {
			ctx = context.WithValue(ctx, spiderSessionKey{}, strconv.FormatUint(p.generation, 10)+"/"+s.Key)
		}
		data, err = d.runSpider(ctx, *s.Plugin, op, value, flag)
	}
	d.mu.Lock()
	// Only a confirmed missing shared native loader applies across Guard
	// entries. Site-specific init, network and class errors stay independent.
	if issue, ok := err.(spiderIssue); ok && issue.nativeFailure() && guard && d.plan == p {
		if d.nativeFailures == nil {
			d.nativeFailures = make(pluginFailures)
		}
		d.nativeFailures[key] = issue
	} else if err == nil && guard && d.plan == p {
		delete(d.nativeFailures, key)
	}
	if scan != nil {
		switch err {
		case spiderIssue("download"):
			scan[key] = spiderIssue("download")
		case nil:
			delete(scan, key)
		}
	}
	d.mu.Unlock()
	return data, err
}

func singleSpiderDetail(data []byte, id string) ([]cmsVideo, error) {
	data = bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\ufeff"))
	type detail struct {
		cmsVideo
		List json.RawMessage `json:"list"`
	}
	var root struct {
		detail
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &root) != nil || len(root.List) != 0 {
		return nil, errSpider
	}
	v := root.detail
	if v.ID == "" {
		var inner detail
		if json.Unmarshal(root.Data, &inner) != nil || len(inner.List) != 0 {
			return nil, errSpider
		}
		v = inner
	}
	if id == "" || string(v.ID) != id || v.Title == "" || v.Play == "" {
		return nil, errSpider
	}
	return []cmsVideo{v.cmsVideo}, nil
}

func (d *directCatalog) spiderList(ctx context.Context, s cmsSite, p *cmsPlan, field, value string) ([]searchResult, error) {
	op := "search"
	if field == "ids" {
		op = "detail"
		if strings.HasPrefix(value, "tb64_") {
			b, err := base64.RawURLEncoding.DecodeString(value[5:])
			if err != nil {
				return nil, errSpider
			}
			value = string(b)
		}
	}
	rows, _, err := tvbox.Lookup(ctx, tvbox.Site{Key: s.Key, Name: s.Name, Type: tvbox.SiteSpider}, op == "detail", value, 1, func(ctx context.Context, params url.Values) ([]tvbox.VodDetail, int, error) {
		input := params.Get("wd")
		if op == "detail" {
			input = params.Get("id")
		}
		data, err := d.invokeSpider(ctx, p, s, op, input, "")
		if err != nil {
			return nil, 0, err
		}
		rows, count, err := managedCatalog([]byte(data), params.Get("id"))
		if err != nil {
			return nil, 0, spiderIssue("reply")
		}
		return rows, count, nil
	})
	if err != nil {
		return nil, err
	}
	list := managedVideos(rows)
	out := []searchResult{}
	pin := s.cacheIdentity()
	for _, v := range list {
		if v.ID == "" || len(v.ID) > 2048 || v.Title == "" || field == "ids" && string(v.ID) != value {
			continue
		}
		banned := false
		for _, word := range p.Blocked {
			if word != "" && strings.Contains(v.Type, word) {
				banned = true
				break
			}
		}
		if banned {
			continue
		}
		play := v.Play
		groups := v.routes
		v.routes = nil
		v.Play = ""
		v.Lines = nil
		item := v.result(s)
		if field == "ids" {
			item.spiderDetailID = value
			var alternatives []spiderLine
			var best episodeCoverage
			if groups == nil {
				groups = tvbox.ManagedRoutes(v.From, play)
			}
			for _, group := range groups {
				flag := group.Flag
				// BiliGuard appends unrelated recommendations as a playlist.
				// They must never win by length or become episode backups.
				if s.Plugin.Spider == "BiliGuard" && (strings.Contains(flag, "相关") ||
					strings.Contains(flag, "推荐") || strings.Contains(flag, "其他")) {
					continue
				}
				var eps []spiderEpisode
				var titles []string
				for _, episode := range group.Episodes {
					name, id := episode.Name, episode.URL
					if id == "" || len(id) > 8192 || len(eps) >= 1000 {
						continue
					}
					eps = append(eps, spiderEpisode{flag, id, pin})
					titles = append(titles, strings.TrimSpace(name))
				}
				if len(groups) == 1 {
					item.spiderEpisodes, item.EpisodeTitles = eps, titles
					break
				}
				score := lineCoverage(flag, titles)
				if score.main > 0 {
					score.direct = directRoutePriority(flag, eps[0].id)
				}
				if score.main > 0 && len(alternatives) < 16 {
					alternatives = append(alternatives, spiderLine{titles, eps})
				}
				if score.betterThan(best) {
					best = score
					item.spiderEpisodes = eps
					item.EpisodeTitles = titles
				}
			}
			if len(item.spiderEpisodes) == 0 {
				continue
			}
			item.matchSpiderBackup(alternatives)
			item.EpisodeTitles = providerTitles(item.EpisodeTitles, item.spiderEpisodes[0].flag)
			for i := range item.spiderEpisodes {
				item.Episodes = append(item.Episodes, "tvbox-local:"+strconv.Itoa(i))
			}
		}
		out = append(out, item)
		if field == "ids" || len(out) >= 100 {
			break
		}
	}
	if field == "ids" && len(out) == 0 {
		return nil, errSpider
	}
	return out, nil
}

type spiderLine struct {
	titles   []string
	episodes []spiderEpisode
}

// Match only explicit, unique labels.
func uniqueSpiderLabels(titles []string) map[string]int {
	keys := make(map[string]int, len(titles))
	line := searchResult{EpisodeTitles: titles}
	for i := range titles {
		key := episodeKey(line, i)
		if key == "" {
			continue
		}
		if _, exists := keys[key]; exists {
			keys[key] = -1
		} else {
			keys[key] = i
		}
	}
	return keys
}

func (item *searchResult) matchSpiderBackup(lines []spiderLine) {
	if len(lines) < 2 {
		return
	}
	primary := uniqueSpiderLabels(item.EpisodeTitles)
	for _, line := range lines {
		if &line.episodes[0] == &item.spiderEpisodes[0] {
			continue
		}
		for key, j := range uniqueSpiderLabels(line.titles) {
			i, ok := primary[key]
			if !ok || i < 0 || j < 0 || line.episodes[j] == item.spiderEpisodes[i] {
				continue
			}
			for slot, backup := range item.spiderBackup {
				if backup == nil {
					backup = make([]spiderEpisode, len(item.spiderEpisodes))
					item.spiderBackup[slot] = backup
				}
				if backup[i] == line.episodes[j] {
					break
				}
				if backup[i].id == "" {
					backup[i] = line.episodes[j]
					break
				}
			}
		}
	}
}

// Keep only the last confirmed line in memory. Do not retain a media URL,
// an episode ID or a raw plugin argument in the preference.
type spiderLinePreference struct {
	key, flag string
	at        time.Time
}

func (item *searchResult) lineKey(pin string) string {
	return phoneKey(item.Source, item.ID, pin)
}

func (d *directCatalog) rememberLine(item *searchResult, index int, success bool) {
	if d == nil || item.spiderNext == 0 || item.ID == "" {
		return
	}
	ep, ok := item.spiderRoute(index, item.spiderNext-1)
	if !ok || ep.flag == "" || len(ep.flag) > 512 {
		return
	}
	key := item.lineKey(ep.pin)
	d.mu.Lock()
	defer d.mu.Unlock()
	if item.spiderEpoch != d.networkEpoch || d.plan == nil {
		return
	}
	site := d.plan.site(item.Source)
	if site == nil || site.Plugin == nil || site.cacheIdentity() != ep.pin {
		return
	}
	if success {
		d.lastLine = spiderLinePreference{key, ep.flag, time.Now()}
	} else if d.lastLine.key == key && d.lastLine.flag == ep.flag {
		d.lastLine = spiderLinePreference{}
	}
}

func (d *directCatalog) preferLine(item *searchResult, index int, pin string) {
	d.mu.Lock()
	hint := d.lastLine
	item.spiderEpoch = d.networkEpoch
	d.mu.Unlock()
	item.spiderPreferred, item.spiderNext = 0, 0
	if hint.flag == "" || !recent(time.Now(), hint.at, 30*time.Minute) || hint.key != item.lineKey(pin) {
		return
	}
	match := -1
	for route := 0; route <= len(item.spiderBackup); route++ {
		ep, ok := item.spiderRoute(index, route)
		if ok && ep.flag == hint.flag {
			if match >= 0 {
				return
			}
			match = route
		}
	}
	if match > 0 {
		item.spiderPreferred = match
	}
}

func (item *searchResult) spiderRoute(index, route int) (spiderEpisode, bool) {
	if index < 0 || index >= len(item.spiderEpisodes) || route < 0 || route > len(item.spiderBackup) {
		return spiderEpisode{}, false
	}
	primary := item.spiderEpisodes[index]
	// Move the preferred line to the front without mutating cached slices.
	// Recovery continues in this same order, never retrying a consumed line.
	if route == 0 {
		route = item.spiderPreferred
	} else if route <= item.spiderPreferred {
		route--
	}
	if route == 0 {
		return primary, primary.id != ""
	}
	line := item.spiderBackup[route-1]
	if index >= len(line) {
		return spiderEpisode{}, false
	}
	ep := line[index]
	return ep, ep.id != "" && ep.pin == primary.pin
}

func (c *apiClient) resolvePhoneSpider(ctx context.Context, item *searchResult, index int) error {
	return c.resolveSpiderRoutes(ctx, item, index, 0, nil)
}

func (c *apiClient) resolveSpiderRoutes(ctx context.Context, item *searchResult, index, start int, failed map[string]bool) (err error) {
	if !c.spiderEnabled() || c.scope.special(item.Source) || index < 0 || index >= len(item.spiderEpisodes) || index >= len(item.Episodes) {
		return errSpider
	}
	ep := item.spiderEpisodes[index]
	p := c.directPlan(ctx)
	if p == nil {
		return errSpider
	}
	if site := p.site(item.Source); site != nil && site.Plugin != nil && site.cacheIdentity() == ep.pin {
		s := *site
		if start == 0 {
			c.direct.preferLine(item, index, ep.pin)
		}
		defer func() {
			d := c.direct
			d.mu.Lock()
			defer d.mu.Unlock()
			if p == d.plan && ctx.Err() == nil {
				report := err
				if _, ok := err.(driveShare); ok {
					report = spiderIssue("play")
				}
				d.recordSpiderLocked(s, report)
				key := phoneKey(s.Key, ep.pin, "ids", item.ID)
				entry := d.cache[key]
				if len(entry.items) == 1 && index < len(entry.items[0].spiderEpisodes) && entry.items[0].spiderEpisodes[index] == ep {
					if err != nil {
						delete(d.cache, key)
					} else {
						entry.playedEpisode = index + 1
						entry.firstPlay = time.Time{}
						d.cache[key] = entry
					}
				}
			}
		}()
		request, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		if s.Plugin.Engine == "" && item.spiderDetailID != "" {
			request = context.WithValue(request, spiderDetailIDKey{}, item.spiderDetailID)
		}
		err = spiderIssue("play")
		// Retry a previously parsed quality without calling the plugin again.
		q := item.spiderQuality
		item.spiderQuality = spiderQuality{}
		if start > 0 && start == item.spiderNext && q.available(index) && q.plan == p {
			c.direct.mu.Lock()
			sameNetwork := item.spiderEpoch == c.direct.networkEpoch
			c.direct.mu.Unlock()
			if sameNetwork {
				err = c.chooseMedia(request, p, item, index, q.choices, failed)
				if err != spiderIssue("play") {
					return err
				}
			}
		}
		var fallback driveShare
		for route := start; route <= len(item.spiderBackup); route++ {
			candidate, ok := item.spiderRoute(index, route)
			if !ok {
				break
			}
			if request.Err() != nil {
				return request.Err()
			}
			if !c.spiderEnabled() {
				return errSpider
			}
			var choices []mediaChoice
			choices, err = c.spiderChoices(request, p, s, candidate)
			if err == nil {
				err = c.chooseMedia(request, p, item, index, choices, failed)
			}
			if fallback.link == "" && (err == spiderIssue("play") || err == spiderIssue("call") || err == spiderIssue("reply")) {
				fallback, _ = parseDriveShare(candidate.id)
			}
			if share, ok := err.(driveShare); ok {
				if fallback.link == "" {
					fallback = share
				}
				continue
			}
			switch err {
			case spiderIssue("play"), spiderIssue("call"), spiderIssue("reply"):
				continue
			case nil:
				item.spiderNext = route + 1
				return nil
			default:
				return err
			}
		}
		if fallback.link != "" {
			return fallback
		}
		return err
	}
	return errSpider
}

type spiderPlayback struct {
	URL     json.RawMessage `json:"url"`
	Header  json.RawMessage `json:"header"`
	Headers json.RawMessage `json:"headers"`
	Parse   cmsValue        `json:"parse"`
	Jx      cmsValue        `json:"jx"`
	PlayURL string          `json:"playUrl"`
}

func (v spiderPlayback) requiresParser() bool {
	for _, flag := range []cmsValue{v.Parse, v.Jx} {
		if flag != "" && flag != "0" && flag != "false" {
			return true
		}
	}
	return false
}

func (v spiderPlayback) playbackHeaders() map[string]string {
	return mergeHeaderMaps(tvbox.ParseHeaders(v.Headers), tvbox.ParseHeaders(v.Header))
}

type playbackReply struct {
	danmaku             string
	subs                []tvSubtitle
	labels              map[string]string
	perStream           map[string]map[string]string
	urls                []string
	playURL             string
	headers             map[string]string
	needsParse          bool
	allowDirectFallback bool
}

func decodePlayback(data []byte) (playbackReply, bool) {
	data = bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\ufeff"))
	var root struct {
		spiderPlayback
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &root) != nil {
		return playbackReply{}, false
	}
	reply := playbackReply{playURL: strings.TrimSpace(root.PlayURL), headers: root.playbackHeaders(), needsParse: root.requiresParser()}
	reply.allowDirectFallback = len(root.URL) != 0 && root.Parse == "1" && (root.Jx == "" || root.Jx == "0" || root.Jx == "false")
	// Only the outer envelope can select a parser. An explicit URL always wins.
	if len(root.URL) == 0 {
		var inner spiderPlayback
		if json.Unmarshal(root.Data, &inner) != nil {
			return playbackReply{}, false
		}
		root.URL = inner.URL
		data = root.Data
		reply.headers = mergeHeaderMaps(reply.headers, inner.playbackHeaders())
		reply.needsParse = reply.needsParse || inner.requiresParser()
	}
	if metadata, err := tvbox.PlaybackMetadata(data); err == nil {
		reply.subs = subtitleTracks(metadata.Subs)
		if raw := strings.TrimSpace(metadata.DanmakuURL); len(raw) <= 8192 && cmsMediaURL(raw) {
			reply.danmaku = raw
		}
		if metadata.URL != "" {
			reply.urls = []string{metadata.URL}
		}
	}
	if len(reply.urls) == 0 {
		reply.labels = make(map[string]string)
		reply.perStream = make(map[string]map[string]string)
		reply.urls = labeledPlaybackURLs(root.URL, reply.labels, reply.perStream)
		// Parsers take a single input. Keep a leading drive page for manual
		// recovery, without making it hide the actual parser input or passing
		// its extraction code to the parser. The decoder keeps at most one.
		if reply.needsParse && len(reply.urls) > 1 {
			first := reply.urls[0]
			clean, _ := playbackAddress(first)
			if _, share := parseDriveShare(clean); share {
				copy(reply.urls, reply.urls[1:])
				reply.urls[len(reply.urls)-1] = first
			}
		}
	}
	return reply, len(reply.urls) > 0
}

type mediaChoice struct {
	subs    []tvSubtitle
	url     string
	headers map[string]string
}

// Immutable tail shared by playback snapshots. Never persist signed URLs.
type spiderQuality struct {
	plan    *cmsPlan
	index   int
	choices []mediaChoice
}

func (q spiderQuality) available(index int) bool { return q.index == index && len(q.choices) > 0 }

func (reply playbackReply) stream(raw string, base map[string]string) (string, map[string]string) {
	clean, inline := playbackAddress(raw)
	h := mergeHeaderMaps(base, reply.headers)
	if specific := reply.perStream[raw]; len(specific) > 0 {
		h = mergeHeaderMaps(h, specific)
	}
	return clean, tvbox.PlaybackHeaders(clean, mergeHeaderMaps(h, inline))
}

func (reply playbackReply) directChoices(base map[string]string, parsed bool) []mediaChoice {
	var choices []mediaChoice
	for _, raw := range reply.urls {
		clean, headers := reply.stream(raw, base)
		if _, share := parseDriveShare(clean); share {
			continue
		}
		if cmsEpisodeLink(clean) && (parsed || directVideoLike(clean) || tvbox.IsDirectMediaURL(clean)) {
			choices = append(choices, mediaChoice{url: clean, headers: headers, subs: reply.subs})
		}
	}
	return choices
}

func (c *apiClient) spiderChoices(ctx context.Context, p *cmsPlan, s cmsSite, ep spiderEpisode) ([]mediaChoice, error) {
	var relay string
	ctx = context.WithValue(ctx, spiderMediaKey{}, &relay)
	data, err := c.direct.invokeSpider(ctx, p, s, "play", ep.id, ep.flag)
	if err != nil {
		return nil, err
	}
	reply, ok := decodePlayback([]byte(data))
	if c.bindSpiderMedia(p, relay) {
		var choices []mediaChoice
		if ok && !reply.needsParse {
			choices = reply.directChoices(nil, false)
		}
		return append(choices, mediaChoice{url: relay, subs: reply.subs}), nil
	}
	if !ok {
		return nil, spiderIssue("play")
	}
	if !reply.needsParse {
		if choices := reply.directChoices(nil, false); len(choices) > 0 {
			return choices, nil
		}
	}
	clean, inline := playbackAddress(reply.urls[0])
	if share, ok := parseDriveShare(clean); ok {
		return nil, share
	}
	if directVideoLike(clean) && !cmsEpisodeLink(clean) {
		return nil, spiderIssue("play")
	}
	choices, err := c.jsonParseEpisode(ctx, clean, ep.flag, reply.playURL, s.Parses, mergeHeaderMaps(reply.headers, inline))
	if err == nil && len(choices) == 0 && reply.allowDirectFallback && ctx.Err() == nil {
		choices = reply.directChoices(nil, false)
	}
	for i := range choices {
		if len(choices[i].subs) == 0 {
			choices[i].subs = reply.subs
		}
	}
	if len(choices) == 0 && err == nil {
		err = reply.shareError()
	}
	return choices, err
}

func (c *apiClient) chooseMedia(ctx context.Context, p *cmsPlan, item *searchResult, index int, choices []mediaChoice, failed map[string]bool) error {
	for i, choice := range choices {
		if failed[androidMediaKey(choice.url)] {
			continue
		}
		c.direct.mu.Lock()
		current := c.direct.plan == p
		c.direct.mu.Unlock()
		if !current || ctx.Err() != nil || !c.spiderEnabled() {
			return errSpider
		}
		media, err := c.preparePlayableMedia(ctx, choice.url, choice.headers)
		if err != nil || failed[androidMediaKey(media)] {
			continue
		}
		item.setEpisodeMedia(index, media)
		item.tvSubtitles = choice.subs
		if i+1 < len(choices) {
			item.spiderQuality = spiderQuality{p, index, choices[i+1:]}
		}
		return nil
	}
	return spiderIssue("play")
}
