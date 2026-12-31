package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/atomicfile"
	"github.com/egoist/mygo/ui"
)

// This directory is scoped to one signed-in Android account and excluded
// from both subscription import and watch sync.
type phoneJSAccess struct{ site, dir string }

func phoneJSProfile(site, dir string) *phoneJSAccess {
	if !strings.HasPrefix(site, "https://") || !filepath.IsAbs(dir) {
		return nil
	}
	return &phoneJSAccess{site: site, dir: dir}
}

var errJSList = errors.New("请选择匹配当前账号片源的 JS 授权清单，最多 1 MiB、16 个片源、64 个地址")

func (a *phoneJSAccess) validate(grants []localJSGrant, p *cmsPlan) error {
	if len(grants) == 0 || len(grants) > 16 {
		return errJSList
	}
	if p == nil {
		return errors.New("未获取到当前账号片源，请检查登录和网络")
	}
	seen := map[string]bool{}
	total := 0
	for _, g := range grants {
		total += len(g.Post) + len(g.Modules)
		if total > 64 || len(g.Post)+len(g.Modules) == 0 || seen[g.SiteKey] ||
			strings.IndexFunc(g.SiteKey, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
			return errJSList
		}
		seen[g.SiteKey] = true
		if !slices.ContainsFunc(p.Sources, func(s cmsSite) bool {
			return s.validSpider() && g.validFor(a.site, s.Plugin)
		}) {
			return errors.New("清单与当前站点、片源、脚本指纹或授权域名不符。仅支持站长已固定 SHA-256 的 JS 片源")
		}
	}
	return nil
}

// Replace instead of merging: the authority written to disk must be exactly
// the list the user just reviewed. An empty list explicitly revokes all.
func (a *phoneJSAccess) replace(grants []localJSGrant, p *cmsPlan) error {
	if len(grants) > 0 {
		if err := a.validate(grants, p); err != nil {
			return err
		}
	}
	raw, err := json.Marshal(grants)
	if err != nil || len(raw) > 1<<20 {
		return errJSList
	}
	if err := atomicfile.Write(filepath.Join(a.dir, "gotube-js.json"), raw, 0600); err != nil {
		return errors.New("无法保存 JS 授权，请检查本机存储")
	}
	return nil
}

func (m *vodManager) androidJSPanel() {
	c := m.profile.api
	if c == nil || c.direct == nil || c.direct.phoneJS == nil || c.direct.phoneJS.dir != m.profile.dir {
		return
	}
	a := c.direct.phoneJS
	t := m.task
	open := ui.NewSignal(false)
	ui.Button("JS 片源授权").Style(touchStyle).Disabled(t.busy).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		ui.Text("仅导入自己审查过的 gotube-js.json。额外授权允许脚本向指定地址提交数据或加载固定指纹的模块。授权仅在本机当前站点和账号下生效。").Style(mutedStyle)
		file := ui.NewSignal("")
		preview := ui.NewSignalFunc([]localJSGrant(nil), nil)
		editing := ui.NewSignal(false)
		clear := func() { file.Set(""); preview.Set(nil); editing.Set(false) }
		save := func(grants []localJSGrant) {
			m.run(20*time.Second, func(ctx context.Context) (func(), error) {
				var plan *cmsPlan
				if len(grants) != 0 {
					plan = c.directPlan(ctx)
				}
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				if err := a.replace(grants, plan); err != nil {
					return nil, err
				}
				c.resetSpiderPlan()
				return func() {
					clear()
					if len(grants) == 0 {
						t.status.Set("已撤销本机 JS 扩展授权")
					} else {
						t.status.Set("已更新本机 JS 授权，请重新搜索")
					}
				}, nil
			})
		}
		ui.Button("查看已保存授权").Style(touchStyle).Disabled(t.busy).OnClick(func() {
			clear()
			m.run(5*time.Second, func(context.Context) (func(), error) {
				rows, err := readJSGrants(a.dir)
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return nil, errors.New("无法读取授权，请重新导入或撤销授权")
				}
				return func() {
					if len(rows) == 0 {
						t.status.Set("当前账号没有额外授权")
						return
					}
					preview.Set(rows)
				}, nil
			})
		})
		ui.Button("选择 JS 授权清单").Style(touchStyle).Disabled(t.busy).OnClick(func() { clear(); m.pickTextFile("选择 gotube-js.json", file) })
		ui.Show(func() bool { return file.Get() != "" }, func() {
			ui.Button("校验并预览授权").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				raw := strings.TrimPrefix(file.Peek(), "\ufeff")
				m.run(20*time.Second, func(ctx context.Context) (func(), error) {
					var grants []localJSGrant
					if len(raw) > 1<<20 || json.Unmarshal([]byte(raw), &grants) != nil {
						return nil, errJSList
					}
					if err := a.validate(grants, c.directPlan(ctx)); err != nil {
						return nil, err
					}
					return func() { file.Set(""); editing.Set(true); preview.Set(grants) }, nil
				})
			})
		})
		ui.Dynamic(func() {
			list := preview.Get()
			if len(list) == 0 {
				return
			}
			ui.Text(fmt.Sprintf("%s · %d 个片源", a.site, len(list)))
			for _, g := range list {
				ui.Text(g.SiteKey)
				ui.Text(g.Jar).Style(mutedStyle)
				ui.Text("SHA-256 " + g.SHA256).Style(mutedStyle)
				for _, endpoint := range g.Post {
					ui.Text("POST " + endpoint)
				}
				for _, endpoint := range slices.Sorted(maps.Keys(g.Modules)) {
					ui.Text("模块 " + endpoint)
					ui.Text("SHA-256 " + g.Modules[endpoint]).Style(mutedStyle)
				}
			}
			if editing.Get() {
				confirmedAdminAction(t, "替换本机授权", "确认已审核以上脚本、目的地址和模块指纹，并替换此账号原有的 JS 授权？", func() { save(list) })
			}
			ui.Button("关闭清单").Style(touchStyle).Disabled(t.busy).OnClick(clear)
		})
		confirmedAdminAction(t, "撤销全部 JS 扩展授权", "当前账号的 JS 片源将恢复默认联网权限。继续吗？", func() { save([]localJSGrant{}) })
	})
}
