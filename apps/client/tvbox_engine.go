package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Windows T3 runs outside Android's isolated UID. A subscription cannot
// select the engine directory, add a trusted entry, or supply executable bytes.
type desktopGrant struct {
	Site    string `json:"site"`
	SiteKey string `json:"siteKey"`
	Spider  string `json:"spider"`
	SHA256  string `json:"sha256"`
	Ext     string `json:"ext"`
}

type desktopEngine struct {
	mu         sync.RWMutex
	root, site string
	grants     map[desktopGrant]bool
	drpy       map[desktopGrant]map[string]string
	urls       map[string]string
	rpc        *tvbox.LocalEngine
	manager    *engineManager
	server     *http.Server
	closed     bool
}

func desktopEngineForSite(site string) *desktopEngine {
	root := os.Getenv("GOTUBE_T3_DIR")
	engine := readDesktopGrants(site, root)
	if engine == nil {
		return nil
	}
	engine.rpc = tvbox.OpenLocalEngine(root)
	if engine.rpc == nil {
		return nil
	}
	return engine
}

func readDesktopGrants(site, root string) *desktopEngine {
	if !filepath.IsAbs(root) || filepath.VolumeName(root) == "" || len(root) < 3 || root[1] != ':' {
		return nil
	}
	file, err := os.Open(filepath.Join(root, "gotube-sites.json"))
	if err != nil {
		return nil
	}
	defer file.Close()
	var list []desktopGrant
	data, err := io.ReadAll(io.LimitReader(file, 1<<20+1))
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &list) != nil {
		return nil
	}
	engine := &desktopEngine{root: root, site: site, grants: map[desktopGrant]bool{}, urls: map[string]string{}}
	for _, g := range list {
		if g.Site == site && g.SiteKey != "" && spiderDigest.MatchString(g.SHA256) && spiderClass.MatchString(g.Spider) {
			engine.grants[g] = true
		}
	}
	if len(engine.grants) == 0 {
		return nil
	}
	return engine
}

func (e *desktopEngine) allowed(p phoneSpider) bool {
	return e != nil && (e.manager == nil || e.manager.ready()) && p.Engine == "" && !p.DevicePin && spiderDigest.MatchString(p.SHA256) &&
		e.grants[desktopGrant{e.site, p.SiteKey, p.Spider, p.SHA256, p.Ext}]
}

func (e *desktopEngine) archive(p phoneSpider) (string, error) {
	if !e.allowed(p) {
		return "", errSpider
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", errSpider
	}
	if uri := e.urls[p.SHA256]; uri != "" {
		return uri, nil
	}
	file, err := os.Open(filepath.Join(e.root, "jars", p.SHA256+".jar"))
	if err != nil {
		return "", spiderIssue("download")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, (8<<20)+1))
	sum := sha256.Sum256(data)
	if err != nil || len(data) == 0 || len(data) > 8<<20 || hex.EncodeToString(sum[:]) != p.SHA256 {
		return "", spiderIssue("digest")
	}
	base, err := e.serveLocked()
	if err != nil {
		return "", err
	}
	route := "/" + rand.Text() + "/" + p.SHA256 + ".jar"
	e.assetLocked(route, "application/java-archive", data)
	uri := base + route
	e.urls[p.SHA256] = uri
	return uri, nil
}

func (e *desktopEngine) serveLocked() (string, error) {
	if e.server == nil {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return "", errSpider
		}
		e.server = &http.Server{Addr: ln.Addr().String(), Handler: http.NewServeMux(), ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 20 * time.Second}
		go func() { _ = e.server.Serve(ln) }()
	}
	return "http://" + e.server.Addr, nil
}

func (e *desktopEngine) assetLocked(route, mime string, data []byte) {
	host := e.server.Addr
	e.server.Handler.(*http.ServeMux).HandleFunc("GET "+route, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Header.Get("Origin") != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, route, time.Time{}, bytes.NewReader(data))
	})
}

func (e *desktopEngine) invoke(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
	uri, err := e.archive(p)
	if err != nil {
		return "", err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed || ctx.Err() != nil {
		return "", errSpider
	}
	site := tvbox.Site{Key: p.SiteKey, Type: tvbox.SiteSpider, API: "csp_" + p.Spider, Jar: uri, Ext: p.Ext}
	reply, err := e.rpc.Invoke(ctx, site, op, value, flag)
	if err != nil || op != "play" || !strings.Contains(reply, "127.0.0.1") && !strings.Contains(reply, "localhost") {
		return reply, err
	}
	return desktopControlReply(ctx, reply, e.rpc.ResolveControl), nil
}

// Only an approved JVM play response can request a PG control operation.
// Keep labels and sibling qualities intact when one control fails.
func desktopControlReply(ctx context.Context, reply string, resolve func(context.Context, string) (string, map[string]string, error)) string {
	var root map[string]any
	dec := json.NewDecoder(strings.NewReader(strings.TrimPrefix(reply, "\ufeff")))
	dec.UseNumber()
	if dec.Decode(&root) != nil {
		return reply
	}
	body := root
	if _, ok := body["url"]; !ok {
		body, _ = root["data"].(map[string]any)
	}
	count := 0
	resolveURL := func(raw string) string {
		if count >= 8 || ctx.Err() != nil || !strings.HasPrefix(raw, "http://") {
			return raw
		}
		target, headers, err := resolve(ctx, raw)
		if err == nil && target == raw {
			return raw
		}
		count++
		if err != nil || !cmsMediaURL(target) {
			return ""
		}
		if safe := mergeHeaderMaps(nil, headers); len(safe) > 0 {
			b, _ := json.Marshal(safe)
			target += "@Headers=" + string(b)
		}
		return target
	}
	switch urls := body["url"].(type) {
	case string:
		body["url"] = resolveURL(urls)
	case []any:
		for i, entry := range urls {
			switch v := entry.(type) {
			case string:
				urls[i] = resolveURL(v)
			case map[string]any:
				if raw, ok := v["url"].(string); ok {
					v["url"] = resolveURL(raw)
				}
			}
		}
	}
	if count == 0 {
		return reply
	}
	b, err := json.Marshal(root)
	if err != nil || len(b) > 512<<10 {
		return reply
	}
	return string(b)
}
func (e *desktopEngine) close() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return
	}
	e.closed = true
	if e.server != nil {
		_ = e.server.Close()
	}
	if e.rpc != nil {
		_ = e.rpc.Close()
	}
}
