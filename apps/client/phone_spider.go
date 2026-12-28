package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

type phoneSpider struct {
	Engine    string `json:"engine,omitempty"`
	Jar       string `json:"jar"`
	SHA256    string `json:"sha256"`
	DevicePin bool   `json:"devicePin,omitempty"`
	pinSite   string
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
	return c.playbackSettings != nil && strings.HasPrefix(c.base, "https://") && c.directEnabled() &&
		c.playbackSettings.loadSettings().TrustedSpiderSite == c.base
}

func (c *apiClient) devicePinsEnabled() bool {
	return c.spiderEnabled() && c.playbackSettings.loadSettings().DevicePinSite == c.base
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
		d.cancelDetailsLocked()
		d.plan = nil
		d.expires = time.Time{}
		clear(d.cache)
		clear(d.cooldown)
		clear(d.spiderStatus)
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
		b, _ := json.Marshal(s.Plugin)
		return string(b)
	}
	return s.API
}

// Only fixed codes cross the diagnostic boundary. Never show a plugin's
// exception text, URLs, query, initialization data or episode identifiers.
type spiderIssue string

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
	case "init":
		return "插件初始化失败，请检查初始化参数"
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

func (c *apiClient) spiderSummary() string {
	if !c.spiderEnabled() {
		return "请先开启片源直连和 TVBox 本地爬虫"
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

func (d *directCatalog) warmCandidate(now time.Time) *cmsSite {
	if !d.wifiReady || d.preparedPlugin || d.plan == nil || !now.Before(d.expires) {
		return nil
	}
	var best *cmsSite
	var bestCost time.Duration
	for i := range d.plan.Sources {
		s := &d.plan.Sources[i]
		v := d.ranking[s.Key]
		if s.Plugin == nil || s.Plugin.DevicePin || v.Failed || v.Start <= 0 || v.recentStalls(now) > 0 || !recent(now, v.Updated, 30*time.Minute) || !s.validSpider() {
			continue
		}
		// Give frequent, recent sources a bounded advantage without hiding stalls.
		agePenalty := now.Sub(v.Updated) / (time.Minute / (50 * time.Millisecond))
		usageBonus := time.Duration(min(v.Plays, 8)) * 100 * time.Millisecond
		cost := d.ranking.cost(s.Key, now) + agePenalty - usageBonus
		if best == nil || cost < bestCost {
			best, bestCost = s, cost
		}
	}
	return best
}

// At most one recently played, owner-pinned artifact per signed-in session.
// No plugin code or title search is executed during preparation.
func (c *apiClient) preparePluginLocked() {
	d := c.direct
	site := d.warmCandidate(time.Now())
	if site == nil || !c.spiderEnabled() || !c.playbackSettings.loadSettings().NextEpisodePreCache {
		return
	}
	plan := d.plan
	d.preparedPlugin = true
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		d.mu.Lock()
		current := d.plan == plan && d.wifiReady
		d.mu.Unlock()
		if current && c.spiderEnabled() && c.playbackSettings.loadSettings().NextEpisodePreCache {
			_, _ = d.invokeSpider(ctx, plan, *site, "warm", "", "")
		}
	}()
}

func foregroundSpider(ctx context.Context, op string) bool {
	return (op == "detail" || op == "play") && ctx.Value(spiderPreloadKey{}) == nil
}

func (d *directCatalog) nativeSpider(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
	var result struct {
		Data, Issue string
		Workers     int
	}
	budget := int64(22000)
	if until, ok := ctx.Deadline(); ok {
		budget = time.Until(until).Milliseconds() - 200
		if budget <= 0 {
			return "", spiderIssue("busy")
		}
	}
	err := mygo.Native(moonAndroidPlugin).Call(ctx, "tvBoxSpider", map[string]any{
		"plugin": p, "op": op, "value": value, "flag": flag, "budget": budget, "pinSite": p.pinSite,
		"foreground": foregroundSpider(ctx, op),
	}, &result)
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
	if len(result.Data) == 0 || len(result.Data) > 512<<10 {
		return "", spiderIssue("reply")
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
	d.mu.Lock()
	current := p != nil && d.plan == p
	d.mu.Unlock()
	if !current {
		return "", errSpider
	}
	return d.runSpider(ctx, *s.Plugin, op, value, flag)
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
	data, err := d.invokeSpider(ctx, p, s, op, value, "")
	if err != nil {
		return nil, err
	}
	list, _, err := decodeCMS([]byte(data))
	if err != nil {
		return nil, spiderIssue("reply")
	}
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
		v.Play = ""
		v.Lines = nil
		item := v.result(s)
		if field == "ids" {
			flags := strings.Split(v.From, "$$$")
			var alternatives []spiderLine
			for line, group := range strings.Split(play, "$$$") {
				flag := ""
				if line < len(flags) {
					flag = flags[line]
				}
				var eps []spiderEpisode
				var titles []string
				for _, part := range strings.Split(group, "#") {
					name, id, ok := strings.Cut(part, "$")
					if !ok {
						id = part
						name = ""
					}
					id = strings.TrimSpace(id)
					if id == "" || len(id) > 8192 || len(eps) >= 1000 {
						continue
					}
					eps = append(eps, spiderEpisode{flag, id, pin})
					titles = append(titles, strings.TrimSpace(name))
				}
				if len(eps) > 0 && len(alternatives) < 16 {
					alternatives = append(alternatives, spiderLine{titles, eps})
				}
				if len(eps) > len(item.spiderEpisodes) {
					item.spiderEpisodes = eps
					item.EpisodeTitles = titles
				}
			}
			if len(item.spiderEpisodes) == 0 {
				continue
			}
			item.matchSpiderBackup(alternatives)
			for i := range item.spiderEpisodes {
				item.EpisodeTitles[i] = firstNonempty(item.EpisodeTitles[i], strconv.Itoa(i+1))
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

// Match explicit, unique labels before synthesizing display numbers.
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
			if item.spiderBackup == nil {
				item.spiderBackup = make([]spiderEpisode, len(item.spiderEpisodes))
			}
			if item.spiderBackup[i].id == "" {
				item.spiderBackup[i] = line.episodes[j]
			}
		}
	}
}

func (c *apiClient) resolvePhoneSpider(ctx context.Context, item *searchResult, index int) (err error) {
	if !c.spiderEnabled() || c.scope.special(item.Source) || index < 0 || index >= len(item.spiderEpisodes) {
		return errSpider
	}
	ep := item.spiderEpisodes[index]
	p := c.directPlan(ctx)
	if p == nil {
		return errSpider
	}
	for _, s := range p.Sources {
		if s.Key != item.Source || s.Plugin == nil || s.cacheIdentity() != ep.pin {
			continue
		}
		defer func() {
			d := c.direct
			d.mu.Lock()
			defer d.mu.Unlock()
			if p == d.plan && ctx.Err() == nil {
				d.recordSpiderLocked(s, err)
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
		media, err := c.spiderMedia(request, p, s, ep)
		switch err {
		case spiderIssue("play"), spiderIssue("call"), spiderIssue("reply"):
			if index < len(item.spiderBackup) && request.Err() == nil && c.spiderEnabled() {
				backup := item.spiderBackup[index]
				if backup.id != "" && backup.pin == ep.pin {
					media, err = c.spiderMedia(request, p, s, backup)
				}
			}
		}
		if err != nil {
			return err
		}
		item.Episodes[index] = media
		return nil
	}
	return errSpider
}

func (c *apiClient) spiderMedia(ctx context.Context, p *cmsPlan, s cmsSite, ep spiderEpisode) (string, error) {
	data, err := c.direct.invokeSpider(ctx, p, s, "play", ep.id, ep.flag)
	if err != nil {
		return "", err
	}
	var result struct {
		URL   string
		Parse cmsValue
		Jx    cmsValue
	}
	if json.Unmarshal([]byte(data), &result) != nil || (result.Parse != "" && result.Parse != "0") ||
		(result.Jx != "" && result.Jx != "0") || !cmsMediaURL(result.URL) {
		return "", spiderIssue("play")
	}
	u, _ := url.Parse(result.URL)
	c.direct.mu.Lock()
	current := c.direct.plan == p
	c.direct.mu.Unlock()
	if !current || ctx.Err() != nil || !spiderDomain.MatchString(strings.ToLower(u.Hostname())) || u.Port() != "" || !c.spiderEnabled() {
		return "", errSpider
	}
	return result.URL, nil
}
