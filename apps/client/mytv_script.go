package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

type managedScript struct {
	identity string
	module   *tvbox.ManagedJS // nil for legacy scripts handled by the native adapter
}

func managedScriptEngine(engine string) bool {
	return engine == "js" || engine == "drpy"
}

func newDesktopCatalog() *directCatalog {
	d := newDirectCatalog()
	d.desktop = true
	d.runSpider = func(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
		if op != "module" || !managedScriptEngine(p.Engine) || p.DevicePin || !spiderDigest.MatchString(p.SHA256) {
			return "", spiderIssue("script")
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.Jar, nil)
		if err != nil {
			return "", spiderIssue("download")
		}
		res, err := d.http.Do(req)
		if err != nil {
			return "", spiderIssue("download")
		}
		defer res.Body.Close()
		const limit = 1 << 20
		data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
		if err != nil || res.StatusCode != 200 || len(data) > limit {
			return "", spiderIssue("download")
		}
		return string(data), nil
	}
	return d
}

var moduleExport = regexp.MustCompile(`\bexport\s+default\b`)

// Desktop has no Android bridge. Give classic sources the same method
// aliases without handing script code a filesystem or a Node module loader.
func desktopModule(source string) string {
	return `const module={exports:{}},exports=module.exports;
` + source + `
const api=typeof __jsEvalReturn==="function"?__jsEvalReturn():module.exports;
export default typeof api==="function"||Object.keys(api).length?api:{
 init:typeof init==="function"?init:undefined,
 home:typeof home==="function"?home:undefined,
 homeContent:typeof homeContent==="function"?homeContent:undefined,
 homeVod:typeof homeVod==="function"?homeVod:undefined,
 homeVideoContent:typeof homeVideoContent==="function"?homeVideoContent:undefined,
 category:typeof category==="function"?category:undefined,
 categoryContent:typeof categoryContent==="function"?categoryContent:undefined,
 search:typeof search==="function"?search:undefined,
 searchContent:typeof searchContent==="function"?searchContent:undefined,
 detail:typeof detail==="function"?detail:undefined,
 detailContent:typeof detailContent==="function"?detailContent:undefined,
 action:typeof action==="function"?action:undefined,
 play:typeof play==="function"?play:undefined,
 playerContent:typeof playerContent==="function"?playerContent:undefined
};`
}

func (d *directCatalog) loadScript(ctx context.Context, p *cmsPlan, s cmsSite) (*managedScript, error) {
	identity := s.cacheIdentity()
	d.mu.Lock()
	cached := d.scripts[s.Key]
	current := p != nil && d.plan == p
	d.mu.Unlock()
	if !current {
		return nil, errSpider
	}
	if cached != nil && cached.identity == identity {
		return cached, nil
	}
	plugin := s.Plugin
	source, err := d.runSpider(ctx, *plugin, "module", "", "")
	if err != nil {
		return nil, err
	}
	if !plugin.DevicePin {
		digest := sha256.Sum256([]byte(source))
		if hex.EncodeToString(digest[:]) != plugin.SHA256 {
			return nil, spiderIssue("digest")
		}
	}
	entry := &managedScript{identity: identity}
	if d.desktop && plugin.Engine == "drpy" && !moduleExport.MatchString(source) {
		source = desktopRule(source)
	} else if d.desktop && !moduleExport.MatchString(source) {
		source = desktopModule(source)
	}
	if d.desktop || moduleExport.MatchString(source) {
		entry.module, err = tvbox.CompileManagedJS(tvbox.Site{Type: tvbox.SiteSpider, Key: s.Key, Name: s.Name, API: plugin.Jar, Ext: plugin.Ext}, strings.TrimPrefix(source, "\ufeff"))
		if err != nil {
			return nil, spiderIssue("script")
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if d.plan != p {
		return nil, errSpider
	}
	if actual := d.scripts[s.Key]; actual != nil && actual.identity == identity {
		return actual, nil
	}
	if d.scripts == nil {
		d.scripts = make(map[string]*managedScript)
	}
	if len(d.scripts) >= 32 {
		for key := range d.scripts {
			delete(d.scripts, key)
			break
		}
	}
	d.scripts[s.Key] = entry
	return entry, nil
}

// Never give a module the signed-in GoTube client or the right to choose
// another endpoint after a redirect. Each call has its own network budget.
type scriptTransport struct {
	d      *directCatalog
	plan   *cmsPlan
	hosts  []string
	calls  atomic.Int32
	denied atomic.Bool
}

func (t *scriptTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		defer r.Body.Close()
	}
	u := r.URL
	t.d.mu.Lock()
	current := t.plan != nil && t.d.plan == t.plan
	t.d.mu.Unlock()
	if !current || r.Method != "GET" || u.Scheme != "https" || u.User != nil || u.Port() != "" || !slices.Contains(t.hosts, strings.ToLower(u.Hostname())) || t.calls.Add(1) > 5 {
		t.denied.Store(true)
		return nil, spiderIssue("denied")
	}
	clean, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	res, err := t.d.http.Do(clean)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, spiderIssue("call")
	}
	const limit = 192 << 10
	b, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(b) > limit {
		return nil, spiderIssue("reply")
	}
	res.Body = io.NopCloser(bytes.NewReader(b))
	res.ContentLength = int64(len(b))
	res.Header = http.Header{"Content-Type": []string{res.Header.Get("Content-Type")}}
	return res, nil
}

func (d *directCatalog) runManagedScript(ctx context.Context, p *cmsPlan, s cmsSite, op, value, flag string) (string, error) {
	entry, err := d.loadScript(ctx, p, s)
	if err != nil {
		return "", err
	}
	if entry.module == nil {
		return d.runSpider(ctx, *s.Plugin, op, value, flag)
	}
	tr := &scriptTransport{d: d, plan: p, hosts: s.Plugin.Hosts}
	ctx, cancel := context.WithTimeout(ctx, 5500*time.Millisecond)
	defer cancel()
	result, err := entry.module.Invoke(ctx, &http.Client{Transport: tr}, op, value, flag)
	d.mu.Lock()
	stillCurrent := d.plan == p
	d.mu.Unlock()
	if !stillCurrent {
		return "", errSpider
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		if tr.denied.Load() {
			return "", spiderIssue("denied")
		}
		return "", spiderIssue("script")
	}
	if len(result) == 0 || len(result) > 192<<10 {
		return "", spiderIssue("reply")
	}
	if op == "play" && strings.HasPrefix(strings.TrimSpace(result), "https://") {
		b, _ := json.Marshal(map[string]string{"url": strings.TrimSpace(result)})
		return string(b), nil
	}
	return result, nil
}
