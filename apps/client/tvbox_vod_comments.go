// Adapted from MyDouyin ce63a428cf4f tv_danmaku.go and tv_player.go (Apache-2.0).
package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Only descriptive metadata goes into searches. Never populate the episode
// slots with the stream addresses or plugin IDs from the original film.
func (c vodCursor) lookup() tvbox.OnlineSubQuery {
	item := c.film.hit.item
	q := tvbox.OnlineSubQuery{Title: watchText(item.Title)}
	if len(item.Year) == 4 && atoi(item.Year) > 0 {
		q.Year = item.Year
	}
	eps := c.line().Episodes
	_, season, _ := tvbox.ParseVodTitle(q.Title)
	d := searchResult{Episodes: make([]string, len(eps)), EpisodeTitles: make([]string, len(eps))}
	for i, ep := range eps {
		if !ep.GeneratedName {
			d.EpisodeTitles[i] = watchText(ep.Name)
		}
	}
	for ref, slot := range providerEpisodeSlots(&d) {
		if slot != c.index {
			continue
		}
		if ref.season > 0 {
			season = ref.season
		}
		if len(eps) > 1 || season > 0 || numberedEpisode(d.EpisodeTitles[slot]) != "" {
			q.Episode = ref.number
		}
	}
	q.IsTV = len(eps) > 1 || season > 0 || q.Episode > 0
	if q.IsTV {
		q.Season = max(1, season)
	}
	return q
}
func vodMatchName(q tvbox.OnlineSubQuery) string {
	if !q.IsTV || q.Title == "" {
		return q.Title
	}
	if q.Episode <= 0 {
		return ""
	}
	if q.Season > 1 {
		return fmt.Sprintf("%s S%02dE%02d", q.Title, q.Season, q.Episode)
	}
	return fmt.Sprintf("%s 第%d集", q.Title, q.Episode)
}

func (a *app) commentLayer(state *ui.Signal[platformVideoState], chrome androidPlayback, rate *ui.Signal[int]) {
	if chrome.comments == nil {
		return
	}
	comments := chrome.comments.Get
	if a.store != nil {
		if limit := a.store.loadSettings().commentLimit(); limit > 0 {
			comments = ui.NewMemoFunc(func() []timedComment { return limitComments(chrome.comments.Get(), limit) }, nil).Get
		}
	}
	renderComments(state, chrome, rate, comments)
}

// One slot per provider. Re-matching replaces just that provider. A change of
// quality reuses the current set, an explicit episode change starts afresh.
const (
	vodSiteComments = iota
	vodFeedComments
	vodCustomComments
	vodCommentSlots
)

type vodComments struct {
	batches [vodCommentSlots]commentBatch
	names   [vodCommentSlots]string
	track   *commentTrack
	style   *ui.Signal[commentOptions]
	hidden  *ui.Signal[bool]
}

func newVODComments(chrome *androidPlayback, prefs settings) *vodComments {
	visible := ui.NewSignalFunc([]timedComment(nil), nil)
	d := &vodComments{style: ui.NewSignal(prefs.Comments.normalized()), hidden: ui.NewSignal(false), track: &commentTrack{visible: visible, raw: ui.NewSignalFunc([]timedComment(nil), nil)}}
	chrome.commentStyle = d.style
	chrome.comments = visible
	chrome.hideComments = d.hidden
	return d
}
func (d *vodComments) set(slot int, name string, batch commentBatch) {
	d.batches[slot] = batch
	d.names[slot] = name
	var items []timedComment
	seen := map[timedComment]bool{}
	for _, b := range d.batches {
		for _, v := range b.items {
			if !seen[v] {
				seen[v] = true
				items = append(items, v)
			}
		}
	}
	slices.SortStableFunc(items, func(a, b timedComment) int { return a.Second - b.Second })
	d.track.load(commentBatch{items: items, rules: d.batches[vodSiteComments].rules})
	if len(batch.items) > 0 {
		d.hidden.Set(false)
	}
}
func (p vodProfile) loadComments(ctx context.Context, source, id string) (commentBatch, error) {
	if !cmsMediaURL(source) || len(source) > 8192 || id != "" && !allowedVOD(source) {
		return commentBatch{}, errCMS
	}
	rows, err := tvbox.NewLibraryReader(p.http).LoadDanmaku(ctx, source, id)
	if err != nil {
		return commentBatch{}, err
	}
	var items []timedComment
	for _, row := range rows {
		if row.At < 0 || row.At >= 24*time.Hour {
			continue
		}
		text := truncateRunes(strings.Join(strings.Fields(row.Text), " "), 60)
		if text != "" {
			items = append(items, timedComment{int(row.At / time.Second), text})
		}
		if len(items) == 100000 {
			break
		}
	}
	if len(items) == 0 {
		return commentBatch{}, errors.New("没有可用弹幕")
	}
	return commentBatch{items: items}, nil
}
func (m *vodManager) commentSource() {
	open := ui.NewSignal(false)
	t := m.task
	ui.Button("自定义弹幕源").Style(touchStyle).Disabled(t.busy).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		draft := ui.NewSignal(m.watch.LoadState().DanmakuSource)
		ui.Text("可填兼容弹弹play 的 API 或 JSON / XML 直链。使用免登录、无查询参数的公网 HTTPS 地址，留空清除。").Style(mutedStyle)
		ui.TextInput(draft).Autocorrect(false).Label("弹幕源地址").Style(s.Width(s.Fill))
		ui.Button("保存弹幕源").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
			source := strings.TrimSpace(draft.Peek())
			if source != "" && !allowedVOD(source) {
				t.status.Set("请填写无查询参数的公网 HTTPS 弹幕源")
				return
			}
			m.run(5*time.Second, func(context.Context) (func(), error) {
				if _, err := m.watch.SetDanmakuSource(source); err != nil {
					return nil, errors.New("无法保存弹幕源")
				}
				return func() { open.Set(false); t.status.Set("已更新本机弹幕源") }, nil
			})
		})
	})
}
func (m *vodManager) commentTools(d *vodComments, q tvbox.OnlineSubQuery, feed string) {
	m.commentToolsWithFeed(d, q, feed, nil)
}

func (m *vodManager) commentToolsWithFeed(d *vodComments, q tvbox.OnlineSubQuery, feed string, plugin func(context.Context) (commentBatch, error)) {
	a := m.task.a
	open := ui.NewSignal(false)
	ui.Button(func() string {
		if n := len(d.track.visible.Get()); n > 0 {
			return fmt.Sprintf("弹幕 · %d 条", n)
		}
		return "弹幕匹配与聚合"
	}).Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		t := a.task()
		source := m.watch.LoadState().DanmakuSource
		matches := ui.NewSignalFunc([]tvbox.DanmakuEpisode(nil), nil)
		title := ui.NewSignal(q.Title)
		var siteRevision int
		ui.Text("按需加载，多个来源按时间合并去重。匹配时将片名与集号发给所选服务。").Style(mutedStyle)
		run := func(work func(context.Context, *apiClient) (func(), error)) {
			if t.busy.Peek() {
				return
			}
			t.busy.Set(true)
			t.status.Set("")
			ctx, cancel := context.WithTimeout(t.ctx, 20*time.Second)
			a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
				apply, err := work(ctx, c)
				return func() {
					t.busy.Set(false)
					if err != nil || ctx.Err() != nil {
						t.status.Set("未找到弹幕或请求失败，可换源或手动匹配")
						return
					}
					apply()
				}
			})
		}
		load := func(slot int, label, raw, id string) {
			revision := siteRevision
			run(func(ctx context.Context, c *apiClient) (func(), error) {
				var batch commentBatch
				var err error
				if slot == vodSiteComments {
					batch, err = c.comments(ctx, vodMatchName(q))
				} else if slot == vodFeedComments && plugin != nil {
					batch, err = plugin(ctx)
				} else {
					batch, err = m.profile.loadComments(ctx, raw, id)
				}
				return func() {
					if slot == vodSiteComments && revision != siteRevision {
						return
					}
					d.set(slot, label, batch)
					matches.Set(nil)
				}, err
			})
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			if vodMatchName(q) != "" {
				ui.Button("匹配站点弹幕").Style(touchStyle).Disabled(t.busy).OnClick(func() { load(vodSiteComments, "站点弹幕", "", "") })
			}
			if feed != "" {
				ui.Button("加载片源弹幕").Style(touchStyle).Disabled(t.busy).OnClick(func() { load(vodFeedComments, "片源弹幕", feed, "") })
			}
			a.commentSettingsWithMatch(q.Title, d.style, d.track, func(b commentBatch) { siteRevision++; d.set(vodSiteComments, "手动匹配", b) })
		})
		ui.Dynamic(func() {
			if len(d.track.raw.Get()) == 0 {
				return
			}
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				ui.Button(func() string {
					if d.hidden.Get() {
						return "开启弹幕"
					}
					return "关闭弹幕"
				}).Style(touchStyle).OnClick(func() { d.hidden.Set(!d.hidden.Peek()) })
				ui.Button("清除弹幕").Style(touchStyle).Disabled(t.busy).OnClick(func() { d.batches = [vodCommentSlots]commentBatch{}; d.set(0, "", commentBatch{}); t.status.Set("") })
			})
			for i, b := range d.batches {
				if len(b.items) > 0 {
					ui.Button(fmt.Sprintf("移除 %s · %d 条", d.names[i], len(b.items))).Style(touchStyle).Disabled(t.busy).OnClick(func() { d.set(i, "", commentBatch{}) })
				}
			}
		})
		t.feedback()
		if source == "" || !allowedVOD(source) {
			ui.Text("可在订阅管理页添加自定义弹幕源").Style(mutedStyle)
			return
		}
		ui.TextInput(title).Label("自定义弹幕源搜索片名").ReadOnly(t.busy).Style(s.Width(s.Fill))
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Button("搜索弹幕").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				name := watchText(title.Peek())
				if name == "" {
					t.status.Set("请填写片名")
					return
				}
				matches.Set(nil)
				run(func(ctx context.Context, _ *apiClient) (func(), error) {
					rows, err := tvbox.NewLibraryReader(m.profile.http).SearchDanmaku(ctx, source, name)
					return func() {
						matches.Set(rows)
						if len(rows) == 0 {
							t.status.Set("没有匹配的剧集")
						}
					}, err
				})
			})
			ui.Button("加载弹幕直链").Style(touchStyle).Disabled(t.busy).OnClick(func() { load(vodCustomComments, "自定义直链", source, "") })
		})
		ui.Dynamic(func() {
			vodRows(matches.Get(), func(ep tvbox.DanmakuEpisode) {
				label := truncateRunes(strings.TrimSpace(ep.Work+" · "+ep.Title), 90)
				ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() { load(vodCustomComments, label, source, ep.ID) })
			})
		})
	})
}
