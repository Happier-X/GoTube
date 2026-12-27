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
	Engine  string   `json:"engine,omitempty"`
	Jar     string   `json:"jar"`
	SHA256  string   `json:"sha256"`
	Spider  string   `json:"spider"`
	SiteKey string   `json:"siteKey"`
	Ext     string   `json:"ext"`
	Hosts   []string `json:"hosts"`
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

func (c *apiClient) resetSpiderPlan() {
	if d := c.direct; d != nil {
		d.mu.Lock()
		defer d.mu.Unlock()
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
		!spiderDigest.MatchString(p.SHA256) || len(p.Hosts) > 12 || len(p.SiteKey) > 1024 || len(p.Ext) > 16384 || len(p.Jar) > 4096 {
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

func nativeSpider(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
	var result struct{ Data, Issue string }
	budget := int64(22000)
	if until, ok := ctx.Deadline(); ok {
		budget = time.Until(until).Milliseconds() - 200
		if budget <= 0 {
			return "", spiderIssue("busy")
		}
	}
	err := mygo.Native(moonAndroidPlugin).Call(ctx, "tvBoxSpider", map[string]any{
		"plugin": p, "op": op, "value": value, "flag": flag, "budget": budget,
	}, &result)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", spiderIssue("process")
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
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case d.spiderSlots <- struct{}{}:
	}
	defer func() { <-d.spiderSlots }()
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
					titles = append(titles, firstNonempty(name, strconv.Itoa(len(eps))))
				}
				if len(eps) > len(item.spiderEpisodes) {
					item.spiderEpisodes = eps
					item.EpisodeTitles = titles
				}
			}
			if len(item.spiderEpisodes) == 0 {
				continue
			}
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
			}
		}()
		request, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		data, err := c.direct.invokeSpider(request, p, s, "play", ep.id, ep.flag)
		if err != nil {
			return err
		}
		var result struct {
			URL   string
			Parse cmsValue
			Jx    cmsValue
		}
		if json.Unmarshal([]byte(data), &result) != nil || (result.Parse != "" && result.Parse != "0") ||
			(result.Jx != "" && result.Jx != "0") || !cmsMediaURL(result.URL) {
			return spiderIssue("play")
		}
		u, _ := url.Parse(result.URL)
		if !spiderDomain.MatchString(strings.ToLower(u.Hostname())) || u.Port() != "" || !c.spiderEnabled() {
			return errSpider
		}
		item.Episodes[index] = result.URL
		return nil
	}
	return errSpider
}
