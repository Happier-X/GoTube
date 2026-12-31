package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestPhoneJSGrantRoundTrip(t *testing.T) {
	const library = `export const query=async word=>(await net.req("https://feed.example/q",
   {method:"POST",data:{word},postType:"json",headers:{Cookie:"private",Authorization:"private"}})).content;`
	const source = `import {query} from "./helper.js"; export default {search:query};`
	var imports, posts int
	d, s, g := managedJSFixture(t, source, func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://feed.example/helper.js":
			imports++
			return updateResponse(200, library), nil
		case "https://feed.example/q":
			posts++
			if r.Method != "POST" || r.Body == nil || len(r.Header) != 1 || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("unexpected headers", r.Header)
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != `{"word":"abc"}` {
				t.Fatal(string(body), err)
			}
			return updateResponse(200, "ok"), nil
		}
		t.Fatal("unexpected endpoint")
		return nil, errSpider
	})
	d.desktop = false
	d.desktopSite = ""
	d.phoneJS = phoneJSProfile(g.Site, t.TempDir())
	d.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op != "module" {
			return "", errSpider
		}
		return source, nil
	}
	call := func() (string, error) { return d.invokeSpider(t.Context(), d.plan, s, "search", "abc", "") }
	g.Modules = map[string]string{"https://feed.example/helper.js": fmt.Sprintf("%x", sha256.Sum256([]byte(library)))}
	g.Post = []string{"https://feed.example/q"}
	writeJSGrant(t, g)
	if _, err := call(); err == nil || imports != 0 || posts != 0 {
		t.Fatal("desktop grant leaked to phone")
	}
	if err := d.phoneJS.replace([]localJSGrant{g}, d.plan); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got, err := call(); err != nil || got != "ok" {
			t.Fatal(got, err)
		}
	}
	if imports != 1 || posts != 2 {
		t.Fatal(imports, posts)
	}
	if localJSApproval(t.TempDir(), g.Site, s.Plugin) != nil {
		t.Fatal("different user")
	}
	if err := d.phoneJS.replace([]localJSGrant{}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := call(); err == nil || imports != 1 || posts != 2 {
		t.Fatal("revoked grant reused")
	}
}

func TestPhoneJSGrantClassicForm(t *testing.T) {
	const source = `async function searchContent(word){
   return (await http("https://feed.example/q",{method:"POST",data:{q:word}})).content;
 }`
	d, s, g := managedJSFixture(t, source, func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.URL.String() != "https://feed.example/q" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Fatal("unexpected request")
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "q=x+y" {
			t.Fatal(string(body), err)
		}
		return updateResponse(200, "posted"), nil
	})
	d.desktop = false
	d.phoneJS = phoneJSProfile(g.Site, t.TempDir())
	d.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		if op == "module" {
			return source, nil
		}
		return "legacy", nil
	}
	call := func() (string, error) { return d.invokeSpider(t.Context(), d.plan, s, "search", "x y", "") }
	if got, err := call(); err != nil || got != "legacy" {
		t.Fatal(got, err)
	}
	g.Post = []string{"https://feed.example/q"}
	if err := d.phoneJS.replace([]localJSGrant{g}, d.plan); err != nil {
		t.Fatal(err)
	}
	if got, err := call(); err != nil || got != "posted" {
		t.Fatal(got, err)
	}
	if err := d.phoneJS.replace([]localJSGrant{}, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := call(); err != nil || got != "legacy" {
		t.Fatal(got, err)
	}
}

func TestPhoneJSGrantScope(t *testing.T) {
	d, site, g := managedJSFixture(t, "script", nil)
	a := phoneJSProfile(g.Site, t.TempDir())
	g.Post = []string{"https://feed.example/q"}
	if err := a.validate([]localJSGrant{g}, d.plan); err != nil {
		t.Fatal(err)
	}
	for _, edit := range []func(*localJSGrant){
		func(g *localJSGrant) { g.Site = "https://other.example" },
		func(g *localJSGrant) { g.Ext = "changed" },
		func(g *localJSGrant) { g.SHA256 = "" },
		func(g *localJSGrant) { g.Post = []string{"https://other.example/q"} },
		func(g *localJSGrant) { g.Post = []string{"https://feed.example/q?x=1"} },
		func(g *localJSGrant) { g.Modules = map[string]string{"https://feed.example/helper.js": "invalid"} },
	} {
		bad := g
		edit(&bad)
		if a.validate([]localJSGrant{bad}, d.plan) == nil {
			t.Fatal("unexpected grant", bad)
		}
	}
	site.Plugin.DevicePin = true
	site.Plugin.SHA256 = ""
	site.Plugin.pinSite = g.Site
	g.SHA256 = ""
	if !site.validSpider() || a.validate([]localJSGrant{g}, d.plan) == nil {
		t.Fatal("device pin should remain GET only")
	}
}

func TestPhoneJSGrantPanel(t *testing.T) {
	dir := t.TempDir()
	c := newAPIClient("https://app.example", "signed-in")
	c.direct = newDirectCatalog()
	c.direct.phoneJS = phoneJSProfile(c.base, dir)
	m := &vodManager{profile: vodProfile{dir: dir, api: c}, task: mobileTask{ctx: t.Context(), busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	tt := newTestUI(t, func() { ui.Column().Children(m.androidJSPanel) }, 390, 1200)
	defer tt.Close()
	if err := tt.Click("JS 片源授权"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{"查看已保存授权", "选择 JS 授权清单", "撤销全部 JS 扩展授权"} {
		if !tt.HasText(label) {
			t.Fatal(tt.Texts())
		}
	}
}
