package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestVODActionGrantAndDiscovery(t *testing.T) {
	p := testVOD(t, func(*http.Request) string { t.Fatal("unexpected network"); return "" })
	c := newAPIClient("https://site.example", "test")
	p.api = c
	c.direct = newDirectCatalog()
	source := cmsSite{Key: "tb_jar_12345678901234567890", Plugin: &phoneSpider{SiteKey: "panconfig", Spider: "FishConfig", Jar: "https://p.example/plugin.jar", Ext: "init", SHA256: strings.Repeat("a", 64)}}
	ctx := t.Context()
	calls := 0
	c.direct.runSpider = func(_ context.Context, _ phoneSpider, op, value, flag string) (string, error) {
		switch op {
		case "home":
			return `{"class":[{"type_id":"a","type_name":"设置"},{"type_id":"b","type_name":"更多"}],"list":[{"vod_id":"3","vod_name":"普通影片"},{"vod_id":"4","vod_name":"质量","action":"quality"}]}`, nil
		case "homeVod":
			return `{"list":[]}`, nil
		case "category":
			if value != "a" {
				t.Fatal("continued after login card")
			}
			return `{"list":[{"vod_id":"1","vod_name":"登入自己网盘","action":"LoginShow"}]}`, nil
		case "action":
			calls++
			if value != "LoginShow" || flag != "" {
				t.Fatal("invalid config action")
			}
			return `{"type":"menu","option":[{"name":"夸克登录","action":"loginQuark"}]}`, nil
		}
		t.Fatal(op)
		return "", errSpider
	}
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{source}})
	sel := openVODFixture(t, p, `{"spider":"https://p.example/plugin.jar","sites":[{"key":"panconfig","name":"配置中心","type":3,"api":"csp_FishConfig","ext":"init"}]}`)
	q, e := p.actionHome(ctx, sel, sel.cfg.Sites[0])
	if e != nil || len(q.items) != 2 || q.items[0].Action != "LoginShow" || q.grant == nil || calls != 0 {
		t.Fatal(q.items, e, calls)
	}
	dialog, e := p.sendAction(ctx, sel, q, q.items[0].Action)
	if e != nil || len(dialog.Option) != 1 || dialog.Option[0].Action != "loginQuark" || calls != 1 {
		t.Fatal(dialog, e, calls)
	}
	changed := *source.Plugin
	changed.SHA256 = strings.Repeat("b", 64)
	source.Plugin = &changed
	c.installPlanLocked(cmsPlan{Version: 1, Sources: []cmsSite{source}})
	if _, e := p.sendAction(ctx, sel, q, "loginQuark"); !errors.Is(e, errVODChanged) || calls != 1 {
		t.Fatal(e, calls)
	}
	q.site.Key = "changed"
	if _, e := p.sendAction(ctx, sel, q, "loginQuark"); !errors.Is(e, errVODPlugin) {
		t.Fatal(e)
	}
}
func TestVODActionScript(t *testing.T) {
	for _, src := range []string{`export default {action(value){return {type:'msg',msg:value}}}`, desktopModule(`function action(value){return {type:'msg',msg:value}}`)} {
		m, e := tvbox.CompileManagedJS(tvbox.Site{Type: tvbox.SiteSpider, Key: "test", API: "https://assets.example/action.js"}, src)
		if e != nil {
			t.Fatal(e)
		}
		raw, e := m.Invoke(t.Context(), &http.Client{}, "action", "quality", "")
		if e != nil {
			t.Fatal(e)
		}
		p, ok := tvbox.ParseSpiderActionPayload(raw)
		if !ok || p.Msg != "quality" {
			t.Fatal(raw)
		}
	}
}
func TestVODActionFieldsAndImages(t *testing.T) {
	p := &tvbox.SpiderActionPayload{ActionID: "save", Type: "multiInput", Items: []tvbox.SpiderActionInput{{ID: "line", Name: "线路"}, {Name: "质量"}}}
	s, e := actionForm(p, []string{" primary ", "高清"})
	if e != nil || s != `{"actionId":"save","line":"primary","质量":"高清"}` {
		t.Fatal(s, e)
	}
	for _, bad := range []string{"cookie", "Api_key", "密码", "授权码", "line", "actionId"} {
		p.Items[1].ID = bad
		if _, e := actionForm(p, []string{"foo", "bar"}); e == nil {
			t.Fatal(bad)
		}
	}
	for _, bad := range []string{"https://pan.quark.cn.evil.example/qr", "https://pan.quark.cn@evil.example", "data:image/png;base64,foo", "https://drive.uc.cn/qr", "http://pan.quark.cn/qr", "https://127.0.0.1/qr"} {
		if _, ok := officialActionImage(bad, "夸克网盘"); ok {
			t.Fatal(bad)
		}
	}
	if _, ok := officialActionImage("https://pan.quark.cn/qr", "夸克网盘"); !ok {
		t.Fatal("provider QR")
	}
	if home, ok := officialActionImage("https://passport.baidu.com/qr", "百度网盘"); !ok || home.provider != "百度网盘" {
		t.Fatal("provider login origin")
	}
	if _, ok := officialActionImage("https://passport.baidu.com/qr", "夸克网盘"); ok {
		t.Fatal("wrong provider")
	}
}
func TestVODActionUI(t *testing.T) {
	a := &app{}
	var got string
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			task := a.task()
			prompt := ui.NewSignal(&tvbox.SpiderActionPayload{Title: "网盘配置", Option: []tvbox.SpiderActionOption{{Name: "夸克登录", Action: "LoginShow"}}})
			ui.Dynamic(func() {
				vodActionDialog(task, prompt.Get(), "夸克网盘", func(action string) {
					got = action
					prompt.Set(&tvbox.SpiderActionPayload{Title: "清晰度", Type: "input", ID: "save", Value: "1080p", QRCode: "https://evil.example/test"})
				})
			})
		})
	}, 430, 900)
	defer tt.Close()
	if tt.Click("当前网盘 · 夸克登录") != nil || got != "LoginShow" {
		t.Fatal(tt.Texts(), got)
	}
	tt.Advance(time.Second)
	if !tt.HasText("无法确认二维码来源，请改用网盘官网或伴侣登录。") || tt.Click("向插件提交配置") != nil || got != `{"actionId":"save","value":"1080p"}` {
		t.Fatal(tt.Texts(), got)
	}
}
