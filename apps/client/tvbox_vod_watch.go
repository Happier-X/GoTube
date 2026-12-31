// Adapted from MyDouyin ce63a428cf4f tv_player.go and tv_ui.go (Apache-2.0).
// GoTube scopes the upstream watch store to the local account and subscription.
package main

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Reopening the page during an asynchronous checkpoint must see the same
// in-memory history. Keep it separate from subscription edits and imports.
type vodWatchCache struct {
	mu    sync.Mutex
	dir   string
	store *tvbox.Store
}

func (c *vodWatchCache) open(dir string) *tvbox.Store {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.store == nil || c.dir != dir {
		c.dir = dir
		c.store = tvbox.NewStore(filepath.Join(dir, "watch"))
	}
	return c.store
}

func (s vodSource) watchKey() string {
	site := s.page.site
	return phoneKey(s.sel.sub.ID, s.sel.sub.URL, s.sel.cfg.ActiveDepot, site.Key, site.Type, site.API, site.Ext, site.Jar)
}

// Save a stable catalog identifier, never an episode URL, inline headers,
// temporary relay URL, or an entire plugin payload used as a detail ID.
func watchID(id string) bool {
	return id != "" && len(id) <= 512 && !strings.ContainsAny(id, "/\\:?&=#@{}[]%") && strings.IndexFunc(id, unicode.IsControl) < 0
}
func watchText(raw string) string {
	if strings.Contains(raw, "://") || strings.ContainsAny(raw, "?=&") {
		return ""
	}
	return truncateRunes(normalizeSearchQuery(raw), 128)
}
func (d *vodFilm) bookmark() tvbox.FavoriteEntry {
	src := d.hit.source
	id := d.hit.item.ID
	if !watchID(id) {
		return tvbox.FavoriteEntry{}
	}
	return tvbox.FavoriteEntry{SubscriptionID: src.sel.sub.ID, Depot: src.sel.cfg.ActiveDepot, SiteKey: src.watchKey(), SiteName: watchText(src.sel.sub.Name + " · " + src.page.site.Name), VodID: id, Title: firstNonempty(watchText(d.hit.item.Title), "未命名影片")}
}
func vodBookmark(h tvbox.HistoryEntry) tvbox.FavoriteEntry {
	return tvbox.FavoriteEntry{SubscriptionID: h.SubscriptionID, Depot: h.Depot, SiteKey: h.SiteKey, SiteName: h.SiteName, VodID: h.VodID, Title: h.Title}
}

var errWatchSource = errors.New("原订阅、仓库或片源已变更，请重新搜索影片")

func (p vodProfile) reopen(ctx context.Context, st tvbox.State, ref tvbox.FavoriteEntry) (*vodFilm, error) {
	if !watchID(ref.VodID) {
		return nil, errWatchSource
	}
	i := slices.IndexFunc(st.Subscriptions, func(sub tvbox.Subscription) bool { return sub.ID == ref.SubscriptionID })
	if i < 0 {
		return nil, errWatchSource
	}
	sub := st.Subscriptions[i]
	cfg, err := p.load(ctx, sub, ref.Depot, "")
	if err != nil {
		return nil, err
	}
	if cfg.ActiveDepot != ref.Depot {
		return nil, errWatchSource
	}
	sel := &vodSelection{sub: sub, cfg: cfg}
	for _, site := range cfg.Sites {
		src := vodSource{sel: sel, page: vodPage{site: site}}
		if src.watchKey() != ref.SiteKey {
			continue
		}
		film, err := p.film(ctx, vodHit{source: src, item: searchResult{ID: ref.VodID, Title: ref.Title}})
		if err != nil {
			return nil, err
		}
		if film.bookmark().Title != ref.Title {
			return nil, errors.New("原影片信息已变化，请重新搜索并确认片名")
		}
		return film, nil
	}
	return nil, errWatchSource
}

func (m *vodManager) history(ref tvbox.FavoriteEntry) (tvbox.HistoryEntry, bool) {
	if m.watch == nil || ref.VodID == "" {
		return tvbox.HistoryEntry{}, false
	}
	return m.watch.LookupHistory(ref.SiteKey, ref.VodID)
}
func (m *vodManager) refreshWatch() { m.revision.Set(m.revision.Peek() + 1) }
func (m *vodManager) favoriteButton(ref tvbox.FavoriteEntry) {
	if m.watch == nil {
		return
	}
	if ref.VodID == "" {
		ui.Text("此片源使用临时影片标识，无法保存收藏和进度").Style(mutedStyle)
		return
	}
	// Favorite writes must not block the playback error or next-episode hooks.
	t := m.task.a.task()
	ui.Button(func() string {
		m.revision.Get()
		if m.watch.IsFavorite(ref.SiteKey, ref.VodID) {
			return "取消收藏"
		}
		return "收藏影片"
	}).Style(touchStyle).Disabled(t.busy).OnClick(func() {
		if t.busy.Peek() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		t.a.runRequest(m.task.ctx, func() {}, func(context.Context, *apiClient) func() {
			_, err := m.watch.ToggleFavorite(ref)
			return func() {
				m.refreshWatch()
				if t.ctx.Err() != nil {
					return
				}
				t.busy.Set(false)
				if err != nil {
					t.status.Set("无法保存收藏，请检查本机存储")
					return
				}
			}
		})
	})
	t.feedback()
}

const (
	vodFavorites = "我的收藏"
	vodHistory   = "观看历史"
)

func (m *vodManager) watchLinks() {
	t := m.task
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		for _, kind := range []string{vodFavorites, vodHistory} {
			ui.Button(kind).Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); m.shelf.Set(kind) })
		}
		if m.following != nil {
			ui.Button(func() string {
				n := 0
				if rows := m.following.Get(); rows != nil {
					for _, r := range *rows {
						if r.New > 0 {
							n++
						}
					}
				}
				if n > 0 {
					return fmt.Sprintf("%s · %d 部更新", vodFollowing, n)
				}
				return vodFollowing
			}).Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); m.shelf.Set(vodFollowing) })
		}
	})
	if !m.hideContinue {
		ui.Dynamic(func() {
			m.revision.Get()
			if rows := m.watch.History(); len(rows) > 0 {
				ui.Button("继续观看 · " + rows[0].Title + " · " + watchProgress(rows[0])).Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); ref := vodBookmark(rows[0]); m.resumeRef = &ref; m.shelf.Set(vodHistory) })
			}
		})
	}
}
func watchProgress(h tvbox.HistoryEntry) string {
	ep := firstNonempty(h.EpisodeName, fmt.Sprintf("第%d集", h.EpisodeIdx+1))
	if watchFinished(h) {
		return ep + " · 已看完"
	}
	progress := ep + " · " + clock(h.Position.Milliseconds())
	if h.Duration > 0 {
		progress += " / " + clock(h.Duration.Milliseconds())
	}
	return progress
}
func (m *vodManager) resumeButtons(d *vodFilm, play func(vodCursor, time.Duration)) {
	if m.watch == nil {
		return
	}
	ui.Dynamic(func() {
		m.revision.Get()
		h, ok := m.history(d.bookmark())
		if !ok {
			return
		}
		c, found := restoreVOD(d, h)
		if !found {
			return
		}
		ui.Text("上次观看 · " + watchProgress(h) + " · " + h.RouteFlag + " " + h.Quality).Style(mutedStyle)
		target, at := c.continuation(h)
		label := "继续播放 · " + target.episode().Name
		if target != c {
			label = "播放下一集 · " + target.episode().Name
		} else if watchFinished(h) {
			label = "重新播放 · " + target.episode().Name
		}
		ui.Button(label).Style(primaryStyle).Disabled(m.task.busy).OnClick(func() { play(target, at) })
		if at > 0 || target != c {
			ui.Button("从头播放 · " + c.episode().Name).Style(touchStyle).Disabled(m.task.busy).OnClick(func() { play(c, 0) })
		}
	})
}
func (m *vodManager) changeWatch(work func() error) {
	m.run(10*time.Second, func(context.Context) (func(), error) {
		err := work()
		return func() {
			m.refreshWatch()
			if err != nil {
				m.task.status.Set("未能保存更改，请检查本机存储")
			}
		}, nil
	})
}
func (m *vodManager) watchList(kind string, open func(tvbox.FavoriteEntry, bool)) {
	t := m.task
	ui.Button("返回订阅管理").Style(touchStyle).Disabled(t.busy).OnClick(func() { t.status.Set(""); m.shelf.Set("") })
	ui.Text(kind).Style(titleStyle)
	ui.Text("仅保存在本机当前账号下，打开时重新读取原订阅和影片详情。").Style(mutedStyle)
	if kind == vodFollowing {
		m.followList(open)
		return
	}
	ui.Dynamic(func() {
		m.revision.Get()
		if kind == vodFavorites {
			fav := m.watch.Favorites()
			if len(fav) == 0 {
				ui.Text("还没有收藏影片").Style(mutedStyle)
			}
			vodRows(fav, func(ref tvbox.FavoriteEntry) {
				ui.Button(ref.Title).Style(touchStyle).Disabled(t.busy).OnClick(func() { open(ref, false) })
				ui.Text(ref.SiteName).Style(mutedStyle)
				if h, ok := m.history(ref); ok {
					ui.Text(watchProgress(h)).Style(mutedStyle)
				}
				ui.Button("取消收藏").Style(touchStyle).Disabled(t.busy).OnClick(func() { m.changeWatch(func() error { _, err := m.watch.ToggleFavorite(ref); return err }) })
			})
			return
		}
		rows := m.watch.History()
		if len(rows) == 0 {
			ui.Text("还没有观看记录").Style(mutedStyle)
			return
		}
		confirmedAdminAction(t, "清空观看历史", "清空本机当前账号的点播历史和续播进度？收藏会保留。", func() { m.changeWatch(m.watch.ClearHistory) })
		vodRows(rows, func(h tvbox.HistoryEntry) {
			ref := vodBookmark(h)
			ui.Button(h.Title + " · " + watchProgress(h)).Style(touchStyle).Disabled(t.busy).OnClick(func() { open(ref, true) })
			ui.Text(strings.Join([]string{h.SiteName, h.RouteFlag, h.UpdatedAt.Local().Format("2006-01-02 15:04")}, " · ")).Style(mutedStyle)
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.Button("查看选集").Style(touchStyle).Disabled(t.busy).OnClick(func() { open(ref, false) })
				ui.Button("删除记录").Style(touchStyle).Disabled(t.busy).OnClick(func() { m.changeWatch(func() error { return m.watch.RemoveHistory(h.SiteKey, h.VodID) }) })
			})
		})
	})
}
