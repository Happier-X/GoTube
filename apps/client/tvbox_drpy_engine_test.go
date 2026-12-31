package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestFullDrpyEngine(t *testing.T) {
	const site = "https://site.example"
	root := t.TempDir()
	dir := filepath.Join(root, "drpy")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for name, src := range map[string]string{
		"drpy2.js": `import {name} from './helper.js';
let url;
export default {
  init(ext){url=ext},
  home(){return JSON.stringify({class:[{type_name:name,type_id:"1"}],list:[]})},
  homeVod(){return JSON.stringify({list:[]})},
  search(word){return JSON.stringify({list:[{vod_id:"id",vod_name:name+word+url.slice(-7)}]})},
  detail(id){return JSON.stringify({list:[{vod_id:id,vod_name:name,vod_play_from:"HD",vod_play_url:"One$1"}]})},
  play(flag,id){return JSON.stringify({url:"https://media.example/"+flag+"/"+id+".mp4",parse:0})}
};`,
		"helper.js": `export const name = 'DRPY';`,
		"rule.js":   `var rule={title:"测试"};`,
	} {
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(src)))
		files[name] = sum
		if err := os.WriteFile(filepath.Join(dir, sum+".js"), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	grants, _ := json.Marshal([]any{map[string]any{"site": site, "siteKey": "demo", "files": files}})
	if err := os.WriteFile(filepath.Join(root, "gotube-drpy.json"), grants, 0600); err != nil {
		t.Fatal(err)
	}
	p := phoneSpider{Spider: "drpy", Engine: "drpy", SiteKey: "demo", SHA256: files["rule.js"]}
	e := &desktopEngine{root: root, site: site, urls: map[string]string{}, drpy: readDrpyGrants(root, site)}
	defer e.close()
	changed := p
	changed.SiteKey = "other"
	if e.fullDrpy(changed) || !e.fullDrpy(p) {
		t.Fatal("site mismatch")
	}
	base, err := e.drpyURL(p)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.Get(base + "rule.js")
	if err != nil {
		t.Fatal(err)
	}
	b, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(b)) != p.SHA256 {
		t.Fatal("unverified rule")
	}
	if err := os.WriteFile(filepath.Join(dir, files["rule.js"]+".js"), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	other := &desktopEngine{root: root, site: site, urls: map[string]string{}, drpy: e.drpy}
	defer other.close()
	if _, err = other.drpyURL(p); err != spiderIssue("digest") {
		t.Fatal("changed asset accepted", err)
	}
	if path := os.Getenv("GOTUBE_TEST_ENGINE"); path != "" {
		rpc, client := tvbox.NewManagedEngine(path)
		e.rpc, e.manager = rpc, &engineManager{client: client}
		ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
		defer cancel()
		for _, step := range []struct{ op, value, flag, want string }{
			{"home", "", "", "DRPY"}, {"search", "abc", "1", "DRPYabcrule.js"},
			{"detail", "id", "", "One$1"}, {"play", "1", "HD", "https://media.example/HD/1.mp4"},
		} {
			raw, err := e.invokeDrpy(ctx, p, step.op, step.value, step.flag)
			if err != nil || !strings.Contains(raw, step.want) {
				t.Fatalf("%s: %v %s", step.op, err, raw)
			}
		}
	}
}
