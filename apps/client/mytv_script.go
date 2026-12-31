package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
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
	post     []string
}

// A subscription or account alone cannot grant additional methods or modules.
// Re-read local approvals before reusing the compiled code and its local store.
type localJSGrant struct {
	Site    string            `json:"site"`
	SiteKey string            `json:"siteKey"`
	Jar     string            `json:"jar"`
	SHA256  string            `json:"sha256"`
	Ext     string            `json:"ext"`
	Post    []string          `json:"post"`
	Modules map[string]string `json:"modules"`
}

func (g localJSGrant) validFor(site string, p *phoneSpider) bool {
	if p == nil || !strings.HasPrefix(site, "https://") || p.SiteKey == "" || p.Engine != "js" || p.DevicePin || !spiderDigest.MatchString(p.SHA256) ||
		g.Site != site || g.SiteKey != p.SiteKey || g.Jar != p.Jar || g.SHA256 != p.SHA256 || g.Ext != p.Ext || len(g.Modules) > 32 || len(g.Post) > 32 {
		return false
	}
	approved := func(raw string) bool {
		u, err := url.Parse(raw)
		return err == nil && u.Scheme == "https" && u.User == nil && u.Host == u.Hostname() &&
			u.Fragment == "" && !u.ForceQuery && u.RawQuery == "" && u.String() == raw &&
			slices.Contains(p.Hosts, u.Hostname())
	}
	for raw, pin := range g.Modules {
		if !approved(raw) || raw == p.Jar || !spiderDigest.MatchString(pin) {
			return false
		}
	}
	for _, raw := range g.Post {
		if !approved(raw) {
			return false
		}
	}
	return true
}

func readJSGrants(dir string) ([]localJSGrant, error) {
	f, err := os.Open(filepath.Join(dir, "gotube-js.json"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, errSpider
	}
	var grants []localJSGrant
	err = json.Unmarshal(raw, &grants)
	return grants, err
}

func localJSApproval(dir, site string, p *phoneSpider) *localJSGrant {
	if !filepath.IsAbs(dir) || !strings.HasPrefix(site, "https://") || p.Engine != "js" || p.DevicePin {
		return nil
	}
	grants, err := readJSGrants(dir)
	if err != nil {
		return nil
	}
	for _, g := range grants {
		if g.Site == site && g.SiteKey == p.SiteKey && g.Jar == p.Jar && g.SHA256 == p.SHA256 && g.Ext == p.Ext {
			if !g.validFor(site, p) {
				return nil
			}
			return &g
		}
	}
	return nil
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

var moduleExport = regexp.MustCompile(`\bexport\s+(?:default\b|\{[^}]*\bas\s+default\b)`)

// Desktop has no Android bridge. Give classic sources the same method
// aliases without handing script code a filesystem or a Node module loader.
func desktopModule(source string) string {
	return `import __gotubeCatvod from "catvod";
const module={exports:{}},exports=module.exports;
function require(name) {
 if(name==="catvod") return __gotubeCatvod;
 throw Error("unsupported module");
}
` + source + `
export default (() => {
 if(typeof __jsEvalReturn==="function") return __jsEvalReturn();
 const api=module.exports;
 if(api && api.default) return api.default;
 if(api!==exports || Object.keys(api).length) return api;
 return {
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
 };
})();`
}

func (d *directCatalog) loadScript(ctx context.Context, p *cmsPlan, s cmsSite) (*managedScript, error) {
	identity := s.cacheIdentity()
	var grant *localJSGrant
	if d.desktop && d.desktopSite != "" {
		grant = localJSApproval(desktopGrantDir(), d.desktopSite, s.Plugin)
	} else if d.phoneJS != nil {
		grant = localJSApproval(d.phoneJS.dir, d.phoneJS.site, s.Plugin)
	}
	if grant != nil {
		identity = phoneKey(identity, grant)
	}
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
	} else if (d.desktop || grant != nil) && !moduleExport.MatchString(source) {
		source = desktopModule(source)
	}
	if d.desktop || grant != nil || moduleExport.MatchString(source) {
		var imports map[string]string
		if grant != nil {
			entry.post, imports = grant.Post, grant.Modules
		}
		entry.module, err = tvbox.CompileManagedJSWithImports(tvbox.Site{Type: tvbox.SiteSpider, Key: s.Key, Name: s.Name, API: plugin.Jar, Ext: plugin.Ext}, strings.TrimPrefix(source, "\ufeff"), imports)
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
	post   []string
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
	if !current || u.Scheme != "https" || u.User != nil || u.Port() != "" || !slices.Contains(t.hosts, strings.ToLower(u.Hostname())) || t.calls.Add(1) > 5 {
		t.denied.Store(true)
		return nil, spiderIssue("denied")
	}
	var body io.Reader
	var contentType string
	if r.Method != http.MethodGet {
		var err error
		contentType, _, err = mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || r.Method != http.MethodPost || !slices.Contains(t.post, u.String()) || r.Body == nil ||
			(contentType != "application/json" && contentType != "application/x-www-form-urlencoded") {
			t.denied.Store(true)
			return nil, spiderIssue("denied")
		}
		const limit = 64 << 10
		data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		if err != nil || len(data) > limit || (contentType == "application/json" && !json.Valid(data)) {
			t.denied.Store(true)
			return nil, spiderIssue("denied")
		}
		body = bytes.NewReader(data)
	}
	clean, err := http.NewRequestWithContext(r.Context(), r.Method, u.String(), body)
	if err != nil {
		return nil, err
	}
	if contentType != "" {
		clean.Header.Set("Content-Type", contentType)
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
	tr := &scriptTransport{d: d, plan: p, hosts: s.Plugin.Hosts, post: entry.post}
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
