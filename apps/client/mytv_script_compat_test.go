package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func managedJSFixture(t *testing.T, source string, route updateRoundTrip) (*directCatalog, cmsSite, desktopJSGrant) {
	t.Helper()
	tmp := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("GOTUBE_T3_DIR", tmp)
	} else {
		t.Setenv("GOTUBE_T3_DIR", "")
		t.Setenv("XDG_CONFIG_HOME", tmp)
		t.Setenv("HOME", tmp)
	}
	rel, err := filepath.Rel(tmp, desktopGrantDir())
	if err != nil || !filepath.IsLocal(rel) {
		t.Fatal("invalid temporary grant directory")
	}
	if err := os.MkdirAll(desktopGrantDir(), 0700); err != nil {
		t.Fatal(err)
	}
	d := newDesktopCatalog()
	d.desktopSite = "https://app.example"
	plugin := &phoneSpider{
		Engine: "js", Spider: "js", SiteKey: "foo", Jar: "https://feed.example/main.js",
		SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(source))), Hosts: []string{"feed.example"},
	}
	site := cmsSite{Key: "tb_js_0123456789abcdefabcd", Plugin: plugin}
	d.plan = &cmsPlan{Version: 1, Sources: []cmsSite{site}}
	d.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == plugin.Jar {
			return updateResponse(200, source), nil
		}
		if route == nil {
			t.Errorf("unexpected request to %s", r.URL)
			return nil, errSpider
		}
		return route(r)
	})
	return d, site, desktopJSGrant{Site: d.desktopSite, SiteKey: plugin.SiteKey, Jar: plugin.Jar, SHA256: plugin.SHA256}
}

func writeJSGrant(t *testing.T, g desktopJSGrant) {
	t.Helper()
	data, err := json.Marshal([]desktopJSGrant{g})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(desktopGrantDir(), "gotube-js.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestManagedJSAsyncStyles(t *testing.T) {
	for name, code := range map[string]string{
		"commonjs": `const {Spider,net}=require("catvod");
			class Demo extends Spider { async search(w){return w+typeof net.http;} }
			module.exports=new Demo();`,
		"factory": `const api={async search(w){return w+typeof req;}};
			async function __jsEvalReturn(){return api;}`,
		"esm":    `import {http} from "catvod"; const api=Promise.resolve({search:w=>w+typeof http}); export {api as default};`,
		"global": `async function searchContent(w){return w+typeof req;}`,
		"action": `function action(w){return w+typeof net.req;}`,
	} {
		t.Run(name, func(t *testing.T) {
			op := "search"
			if name == "action" {
				op = "action"
			}
			d, site, _ := managedJSFixture(t, code, nil)
			if got, err := d.invokeSpider(t.Context(), d.plan, site, op, "词", ""); err != nil || got != "词function" {
				t.Fatalf("result %q, error %v", got, err)
			}
		})
	}
}

func TestManagedJSPinnedImportsAndPOST(t *testing.T) {
	const library = `export const find=async word=>{const r=await net.req("https://feed.example/query",
		{method:"POST",data:{word},postType:"json",headers:{Authorization:"private",Cookie:"private","X-Extra":"private"}});
		return r.content;};`
	const program = `import {find} from './helper.js'; export default {search:find};`
	var imports, posts int
	d, site, grant := managedJSFixture(t, program, func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://feed.example/helper.js":
			imports++
			return updateResponse(200, library), nil
		case "https://feed.example/query":
			posts++
			if r.Method != http.MethodPost || len(r.Header) != 1 || r.Header.Get("Content-Type") != "application/json" {
				t.Errorf("unexpected headers or method %v %v", r.Header, r.Method)
			}
			got, _ := io.ReadAll(r.Body)
			if string(got) != `{"word":"test"}` {
				t.Errorf("unexpected body %q", got)
			}
			return updateResponse(200, "result"), nil
		default:
			t.Errorf("unexpected URL %s", r.URL)
			return nil, errSpider
		}
	})
	call := func() (string, error) {
		return d.invokeSpider(t.Context(), d.plan, site, "search", "test", "")
	}
	if _, err := call(); err == nil || imports != 0 {
		t.Fatal("unapproved module reached transport")
	}
	const module = "https://feed.example/helper.js"
	grant.Modules = map[string]string{module: strings.Repeat("0", 64)}
	writeJSGrant(t, grant)
	if _, err := call(); err == nil || imports != 1 || posts != 0 {
		t.Fatal("digest mismatch", err, imports, posts)
	}
	grant.Modules[module] = fmt.Sprintf("%x", sha256.Sum256([]byte(library)))
	writeJSGrant(t, grant)
	if _, err := call(); err != spiderIssue("denied") || imports != 2 || posts != 0 {
		t.Fatal("unapproved post", err, imports, posts)
	}
	grant.Post = []string{"https://feed.example/query"}
	writeJSGrant(t, grant)
	for i := 0; i < 2; i++ {
		if got, err := call(); err != nil || got != "result" {
			t.Fatalf("result %q, error %v", got, err)
		}
	}
	if imports != 3 || posts != 2 {
		t.Fatal(imports, posts)
	}
	grant.Site = "https://other.example"
	writeJSGrant(t, grant)
	if _, err := call(); err == nil || imports != 3 || posts != 2 {
		t.Fatal("stale grant persisted across sites")
	}
}

func TestManagedJSFormBudget(t *testing.T) {
	const source = `export default {async search(word){
		const r=await http("https://feed.example/query",{method:"POST",data:{q:word}});
		return r.content;
	}}`
	d, site, g := managedJSFixture(t, source, func(r *http.Request) (*http.Response, error) {
		if r.Method != http.MethodPost || r.Body == nil {
			t.Errorf("unexpected request %v", r.URL)
			return nil, errSpider
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != "q=x+y" || r.Header.Get("Content-Type") != "application/x-www-form-urlencoded" {
			t.Errorf("unexpected form %q %v", body, r.Header)
		}
		return updateResponse(200, "ok"), nil
	})
	g.Post = []string{"https://feed.example/query"}
	writeJSGrant(t, g)
	if got, err := d.invokeSpider(t.Context(), d.plan, site, "search", "x y", ""); err != nil || got != "ok" {
		t.Fatal(got, err)
	}
	tr := scriptTransport{d: d, plan: d.plan, hosts: site.Plugin.Hosts, post: g.Post}
	for _, test := range []struct{ method, url, body string }{
		{"PUT", g.Post[0], "{}"},
		{"POST", g.Post[0] + "?x=1", "{}"},
		{"POST", g.Post[0], strings.Repeat("x", 65537)},
		{"POST", g.Post[0], "invalid"},
		{"POST", "https://foreign.example/query", "{}"},
		{"POST", "https://feed.example/elsewhere", "{}"},
		{"GET", g.Post[0], ""},
	} {
		r, err := http.NewRequestWithContext(t.Context(), test.method, test.url, strings.NewReader(test.body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Content-Type", "application/json")
		if _, err = tr.RoundTrip(r); err != spiderIssue("denied") {
			t.Fatal(test.method, test.url, err)
		}
	}
}
