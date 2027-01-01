package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/lounge"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/companion"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

type loungeHost struct {
	server *lounge.Server
	count  int
}

func (h *loungeHost) stop() {
	if h.server != nil {
		h.server.Close()
		h.server = nil
	}
}

func (p vodProfile) loungeCatalog(ctx context.Context, watch *tvbox.Store) (*lounge.Catalog, error) {
	load := func() tvbox.State { return tvbox.NewStore(p.dir).LoadState() }
	cat := &lounge.Catalog{Watch: watch, Subscriptions: func() []lounge.Subscription {
		var list []lounge.Subscription
		for _, sub := range portableVOD(load()).state.Subscriptions {
			list = append(list, lounge.Subscription{Name: sub.Name, URL: sub.URL})
		}
		return list
	}}
	if p.api != nil && p.api.direct != nil && p.api.direct.engineManager != nil {
		cat.Dialogs = p.api.direct.engineManager.client
	}
	st := load()
	cat.Current = func() bool {
		next := load()
		if next.ActiveSubID != st.ActiveSubID || next.ActiveDepotURL != st.ActiveDepotURL {
			return false
		}
		if st.ActiveSubID == "" {
			return true
		}
		for _, sub := range st.Subscriptions {
			if sub.ID != st.ActiveSubID {
				continue
			}
			for _, cur := range next.Subscriptions {
				if cur.ID == sub.ID {
					return cur.URL == sub.URL && cur.UserAgent == sub.UserAgent
				}
			}
		}
		return false
	}
	for _, sub := range st.Subscriptions {
		if sub.ID != st.ActiveSubID || !allowedVOD(sub.URL) {
			continue
		}
		cfg, err := p.load(ctx, sub, st.ActiveDepotURL, "")
		if err != nil {
			return nil, err
		}
		sel := &vodSelection{sub: sub, cfg: cfg}
		cat.Aliases = map[string]string{}
		originals := map[string]bool{}
		remember := func(subID, site string) {
			if original, _, ok := strings.Cut(site, "."); ok && subID == sub.ID && syncSite(site) && len(originals) < 16 {
				originals[original] = true
			}
		}
		for _, h := range watch.History() {
			remember(h.SubscriptionID, h.SiteKey)
		}
		for _, f := range watch.Favorites() {
			remember(f.SubscriptionID, f.SiteKey)
		}
		for _, site := range cfg.Sites {
			page := vodPage{site: site}
			if site.Type == tvbox.SiteSpider {
				if _, err := p.reader(ctx, &page); err != nil {
					continue
				}
			}
			src := vodSource{sel: sel, page: page}
			id := src.watchKey()
			cat.Aliases[src.previousWatchKey(sub.ID)] = id
			for old := range originals {
				cat.Aliases[old+"."+src.previousWatchKey(old)] = id
			}
			cat.Sources = append(cat.Sources, lounge.Source{ID: id, Name: watchText(sub.Name + " · " + site.Name), SubscriptionID: sub.ID, Depot: cfg.ActiveDepot, Site: site, Open: func(ctx context.Context) (*tvbox.Client, error) {
				q := page
				return p.reader(ctx, &q)
			}})
		}
		break
	}
	if !cat.Current() {
		return nil, errors.New("订阅已变更，请重新启动伴侣")
	}
	return cat, ctx.Err()
}

func (m *vodManager) loungePanel() {
	if runtime.GOOS != "windows" {
		return
	}
	t := m.task
	host := &t.a.lounge
	expanded := ui.NewSignal(false)
	ui.Button("客厅伴侣 · Android TV").Style(touchStyle).Disabled(t.busy).OnClick(func() { expanded.Set(!expanded.Peek()) })
	ui.Show(expanded, func() {
		ui.Text("仅在可信局域网开启。已配对的电视可以读取公网订阅、收藏和历史，更新观看记录，并使用当前公网订阅下可用的片源。切换订阅、仓库或插件授权后请重启伴侣。退出账号时自动停止。").Style(mutedStyle)
		revision := ui.NewSignal(0)
		refresh := func() { revision.Set(revision.Peek() + 1) }
		ui.Dynamic(func() {
			revision.Get()
			srv := host.server
			if srv == nil {
				ui.Button("开启客厅伴侣").Style(touchStyle).Disabled(t.busy).OnClick(func() {
					m.run(45*time.Second, func(ctx context.Context) (func(), error) {
						cat, err := m.profile.loungeCatalog(ctx, m.watch)
						if err != nil {
							return nil, err
						}
						return func() {
							if host.server != nil {
								return
							}
							s, err := lounge.Start(filepath.Join(m.profile.dir, "lounge"), "0.0.0.0:9979", cat)
							if err != nil {
								t.status.Set("伴侣启动失败，请检查端口 9979 和本机存储")
								return
							}
							host.server, host.count = s, len(cat.Sources)
							refresh()
						}, nil
					})
				})
				return
			}
			ui.Text(fmt.Sprintf("伴侣运行中 · 已载入 %d 个片源", host.count))
			var addresses []string
			for _, iface := range companion.LocalInterfaces() {
				for _, addr := range iface.IPv4 {
					if addr.IP.IsPrivate() {
						addresses = append(addresses, addr.IP.String()+":9979")
					}
				}
			}
			if len(addresses) == 0 {
				ui.Text("未检测到局域网地址，请检查网络").Style(dangerStyle)
			} else {
				ui.Text(strings.Join(addresses, " · "))
			}
			ui.Text("在电视上核对以下 SHA-256 指纹，完全一致再输入配对码。").Style(mutedStyle)
			ui.Text(srv.DisplayFingerprint())
			if code := srv.Code(); code != "" {
				ui.Text("一次性配对码 " + code + " · 生成后 3 分钟内有效")
			}
			ui.Button("生成新配对码").Style(touchStyle).OnClick(func() { srv.NewCode(); refresh() })
			ui.Button("刷新设备与配对状态").Style(touchStyle).OnClick(refresh)
			for _, d := range srv.Devices() {
				ui.Text(d.Name + " · " + d.Paired.Local().Format("2006-01-02 15:04"))
				ui.Button("撤销此设备").Style(touchStyle).OnClick(func() {
					if srv.Revoke(d.ID) != nil {
						t.status.Set("撤销失败，请检查存储空间")
						return
					}
					refresh()
				})
			}
			ui.Button("停止客厅伴侣").Style(touchStyle).OnClick(func() { host.stop(); refresh() })
		})
	})
}
