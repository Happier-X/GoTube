package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWindowsT3Process(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows companion")
	}
	for _, tool := range []string{"javac", "jar"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("JDK required")
		}
	}
	root := t.TempDir()
	if out, err := exec.Command("javac", "-d", root, "testdata/spider/LocalEngineProbe.java").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := exec.Command("jar", "--create", "--file", filepath.Join(root, "companion-service.jar"), "--main-class", "LocalEngineProbe", "-C", root, "LocalEngineProbe.class").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	const site = "https://site.example"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("fixture jar")))
	p := phoneSpider{SHA256: digest, SiteKey: "key", Spider: "Demo", Ext: "fixture"}
	cfg, err := json.Marshal([]desktopGrant{{site, p.SiteKey, p.Spider, p.SHA256, p.Ext}})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(root, "jars"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "jars", digest+".jar"), []byte("fixture jar"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root, "gotube-sites.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOTUBE_T3_DIR", root)
	if desktopEngineForSite("https://other.example") != nil {
		t.Fatal("site grant leak")
	}
	e := desktopEngineForSite(site)
	if e == nil {
		t.Fatal("local engine missing")
	}
	defer e.close()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	data, err := e.invoke(ctx, p, "search", "fixture", "")
	if err != nil || !strings.Contains(data, "fixture") {
		t.Fatal(err, data)
	}
}

func TestDesktopT3GrantAndArchive(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "jars"), 0700); err != nil {
		t.Fatal(err)
	}
	const content = "fixture jar"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	p := phoneSpider{SiteKey: "site", Spider: "Example", Ext: "original", SHA256: digest}
	g := desktopGrant{"https://site.example", p.SiteKey, p.Spider, digest, p.Ext}
	e := &desktopEngine{root: root, site: g.Site, grants: map[desktopGrant]bool{g: true}, urls: make(map[string]string)}
	defer e.close()
	if !e.allowed(p) {
		t.Fatal("grant not recognized")
	}
	other := p
	other.Ext = "changed"
	if e.allowed(other) {
		t.Fatal("changed ext accepted")
	}
	other = p
	other.DevicePin = true
	if e.allowed(other) {
		t.Fatal("device pin accepted")
	}
	local := filepath.Join(root, "jars", digest+".jar")
	if err := os.WriteFile(local, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := e.archive(p); err != spiderIssue("digest") {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	uri, err := e.archive(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(local, []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(uri)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(body) != content {
		t.Fatal("unverified bytes served")
	}
	req, _ := http.NewRequest("GET", uri, nil)
	req.Header.Set("Origin", "https://site.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("browser access accepted")
	}
	e.close()
	if _, err := e.archive(p); err == nil {
		t.Fatal("closed engine retained")
	}
}
