package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// The full interpreter has JVM host APIs beyond the built-in rule adapter.
// Require a second, local grant for the rule AND its reviewed interpreter.
var drpyAssetName = regexp.MustCompile(`^([a-zA-Z0-9_-]+/)*[a-zA-Z0-9_-][a-zA-Z0-9._-]*\.m?js$`)

func readDrpyGrants(root, site string) map[desktopGrant]map[string]string {
	f, err := os.Open(filepath.Join(root, "gotube-drpy.json"))
	if err != nil {
		return nil
	}
	defer f.Close()
	var grants []struct {
		Site, SiteKey string
		Files         map[string]string
	}
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &grants) != nil {
		return nil
	}
	out := make(map[desktopGrant]map[string]string)
	for _, g := range grants {
		if g.Site != site || g.SiteKey == "" || len(g.Files) > 64 || g.Files["drpy2.js"] == "" || g.Files["rule.js"] == "" {
			continue
		}
		for name, digest := range g.Files {
			if !drpyAssetName.MatchString(name) || !spiderDigest.MatchString(digest) {
				return nil
			}
		}
		out[desktopGrant{site, g.SiteKey, "drpy", g.Files["rule.js"], ""}] = g.Files
	}
	return out
}

func (e *desktopEngine) fullDrpy(p phoneSpider) bool {
	return e != nil && p.Engine == "drpy" && !p.DevicePin && e.drpy[desktopGrant{e.site, p.SiteKey, p.Spider, p.SHA256, p.Ext}] != nil
}

func (e *desktopEngine) drpyURL(p phoneSpider) (string, error) {
	if !e.fullDrpy(p) {
		return "", errSpider
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return "", errSpider
	}
	key := "drpy:" + p.SHA256 + ":" + p.SiteKey
	if url := e.urls[key]; url != "" {
		return url, nil
	}
	assets := map[string][]byte{}
	budget := int64(16 << 20)
	for name, digest := range e.drpy[desktopGrant{e.site, p.SiteKey, p.Spider, p.SHA256, p.Ext}] {
		f, err := os.Open(filepath.Join(e.root, "drpy", digest+".js"))
		if err != nil {
			return "", spiderIssue("download")
		}
		b, err := io.ReadAll(io.LimitReader(f, budget+1))
		f.Close()
		budget -= int64(len(b))
		sum := sha256.Sum256(b)
		if err != nil || budget < 0 || len(b) == 0 || hex.EncodeToString(sum[:]) != digest {
			return "", spiderIssue("digest")
		}
		assets[name] = b
	}
	base, err := e.serveLocked()
	if err != nil {
		return "", err
	}
	prefix := "/" + rand.Text() + "/"
	for name, b := range assets {
		e.assetLocked(prefix+name, "application/javascript; charset=utf-8", b)
	}
	e.urls[key] = base + prefix
	return base + prefix, nil
}

func (e *desktopEngine) invokeDrpy(ctx context.Context, p phoneSpider, op, value, flag string) (string, error) {
	base, err := e.drpyURL(p)
	if err != nil {
		return "", err
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.closed || ctx.Err() != nil || !e.manager.ready() {
		return "", errSpider
	}
	return e.rpc.Invoke(ctx, tvbox.Site{Type: tvbox.SiteSpider, Key: p.SiteKey, API: base + "drpy2.js", Ext: base + "rule.js"}, op, value, flag)
}
