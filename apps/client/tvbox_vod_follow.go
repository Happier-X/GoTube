package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const vodFollowing = "我的追剧"

type vodFollow struct {
	Ref     tvbox.FavoriteEntry
	Route   string
	Known   []string
	New     int
	Checked time.Time
}

type vodFollows []vodFollow

func (rows vodFollows) index(ref tvbox.FavoriteEntry) int {
	return slices.IndexFunc(rows, func(row vodFollow) bool { return row.Ref.SiteKey == ref.SiteKey && row.Ref.VodID == ref.VodID })
}

func (rows *vodFollows) routeFor(d *vodFilm) int {
	if rows == nil {
		return -1
	}
	i := rows.index(d.bookmark())
	if i < 0 {
		return -1
	}
	return slices.IndexFunc(d.detail.Routes, func(line tvbox.PlayRoute) bool { return phoneKey(line.Flag) == (*rows)[i].Route })
}

// Pin one route. Rotated URLs, renamed quality lines and the same episodes
// on a second line must not trigger notifications. Keep only label digests.
func (d *vodFilm) followEpisodes(route string) []string {
	var keys []string
	seen := map[string]bool{}
	for _, line := range d.detail.Routes {
		if phoneKey(line.Flag) != route {
			continue
		}
		for _, ep := range line.Episodes {
			label := vodLabel(ep)
			if label == "" {
				continue
			}
			k := phoneKey(label)[:24]
			if !seen[k] {
				keys = append(keys, k)
				seen[k] = true
			}
		}
		break
	}
	return keys
}
func (row vodFollow) updated(d *vodFilm, now time.Time) (vodFollow, bool) {
	keys := d.followEpisodes(row.Route)
	known := make(map[string]bool, len(row.Known))
	for _, k := range row.Known {
		known[k] = true
	}
	var extra []string
	for _, k := range keys {
		if !known[k] {
			extra = append(extra, k)
		}
	}
	if len(keys) == len(extra) || len(row.Known)+len(extra) > 5000 {
		return row, false
	}
	row.Known = append(slices.Clone(row.Known), extra...)
	row.New += len(extra)
	row.Checked = now
	return row, true
}

var followFiles sync.Mutex
var errFollowFile = errors.New("追剧列表读写失败，请检查本机存储")

// Serialize read-modify-write across page lifetimes, without holding the file
// lock while contacting a subscription. Return a fresh snapshot for the UI.
func (p vodProfile) follows(ctx context.Context, edit func(vodFollows) (vodFollows, error)) (*vodFollows, error) {
	followFiles.Lock()
	defer followFiles.Unlock()
	path := filepath.Join(p.dir, "watch", "following.json")
	var rows vodFollows
	raw, err := os.ReadFile(path)
	if !errors.Is(err, os.ErrNotExist) && (err != nil || json.Unmarshal(raw, &rows) != nil) {
		return nil, errFollowFile
	}
	if edit != nil {
		rows, err = edit(rows)
		if err != nil {
			return nil, err
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		raw, err = json.Marshal(rows)
		if err != nil || p.dir == "" || os.MkdirAll(filepath.Dir(path), 0700) != nil || writePhoneFile(path, raw) != nil {
			return nil, errFollowFile
		}
	}
	return &rows, nil
}

func (m *vodManager) changeFollow(row vodFollow, action string) {
	m.run(8*time.Second, func(ctx context.Context) (func(), error) {
		result, err := m.profile.follows(ctx, func(rows vodFollows) (vodFollows, error) {
			i := rows.index(row.Ref)
			switch {
			case action == "追剧" && i < 0:
				if len(row.Known) == 0 || len(row.Known) > 5000 {
					return nil, errors.New("该线路缺少可识别的分集，或超过 5000 集，请更换线路")
				}
				if len(rows) >= 100 {
					return nil, errors.New("追剧最多保存 100 部")
				}
				rows = append(vodFollows{row}, rows...)
			case i >= 0 && action == "取消追剧":
				rows = slices.Delete(rows, i, i+1)
			case i >= 0 && action == "标为已读":
				rows[i].New = max(0, rows[i].New-row.New)
			}
			return rows, nil
		})
		return func() { m.following.Set(result) }, err
	})
}

func (m *vodManager) checkFollows(force bool) {
	if m.checking.Peek() || m.following.Peek() == nil {
		return
	}
	var due vodFollows
	for _, row := range *m.following.Peek() {
		if force || time.Since(row.Checked) > time.Hour {
			due = append(due, row)
		}
	}
	if len(due) == 0 {
		return
	}
	st := *m.state.Peek()
	m.checking.Set(true)
	m.followStatus.Set("")
	ctx, cancel := context.WithTimeout(m.task.ctx, 90*time.Second)
	m.task.a.runRequest(m.task.ctx, cancel, func(context.Context, *apiClient) func() {
		result, count, err := m.profile.refreshFollows(m.task.ctx, ctx, st, due)
		return func() {
			m.checking.Set(false)
			if err != nil {
				m.followStatus.Set(err.Error())
				return
			}
			m.following.Set(result)
			m.followStatus.Set(fmt.Sprintf("已检查 %d 部，未完成 %d 部", count, len(due)-count))
		}
	})
}

func (m *vodManager) followButton(d *vodFilm, route *ui.Signal[int]) {
	ref := d.bookmark()
	if m.following == nil || ref.VodID == "" || len(d.detail.Routes) == 0 {
		return
	}
	ui.Dynamic(func() {
		rows := m.following.Get()
		if rows == nil {
			return
		}
		if i := rows.index(ref); i >= 0 {
			m.followActions((*rows)[i])
			return
		}
		ui.Button("追剧 · 跟踪当前线路").Style(touchStyle).Disabled(m.task.busy).OnClick(func() {
			index := route.Peek()
			if index < 0 || index >= len(d.detail.Routes) {
				return
			}
			key := phoneKey(d.detail.Routes[index].Flag)
			m.changeFollow(vodFollow{Ref: ref, Route: key, Known: d.followEpisodes(key), Checked: time.Now()}, "追剧")
		})
	})
}
func (m *vodManager) followActions(row vodFollow) {
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		if row.New > 0 {
			ui.Button(fmt.Sprintf("新增 %d 集 · 标为已读", row.New)).Style(primaryStyle).Disabled(m.task.busy).OnClick(func() { m.changeFollow(row, "标为已读") })
		}
		ui.Button("取消追剧").Style(touchStyle).Disabled(m.task.busy).OnClick(func() { m.changeFollow(row, "取消追剧") })
	})
}
func (m *vodManager) followList(open func(tvbox.FavoriteEntry, bool)) {
	ui.Text("进入本机片源或我的追剧时，自动检查上次检查已满一小时的影片。仅跟踪所选线路有名称的分集。原片源失效时保留上次记录。").Style(mutedStyle)
	ui.Button("检查更新").Style(touchStyle).Disabled(m.checking).OnClick(func() { m.checkFollows(true) })
	ui.Show(m.checking, func() { ui.Text("正在检查新集…").Style(mutedStyle) })
	ui.Text(m.followStatus).Style(mutedStyle)
	ui.Dynamic(func() {
		rows := m.following.Get()
		if rows == nil {
			return
		}
		if len(*rows) == 0 {
			ui.Text("在选集页点击追剧，即可在这里查看更新").Style(mutedStyle)
			return
		}
		sorted := slices.Clone(*rows)
		slices.SortStableFunc(sorted, func(a, b vodFollow) int { return b.New - a.New })
		vodRows(sorted, func(row vodFollow) {
			ui.Column().Style(sectionStyle).Children(func() {
				ui.Button(row.Ref.Title).Style(touchStyle).Disabled(m.task.busy).OnClick(func() { open(row.Ref, false) })
				ui.Text(row.Ref.SiteName + " · 上次检查 " + row.Checked.Local().Format("01-02 15:04")).Style(mutedStyle)
				m.followActions(row)
			})
		})
	})
}

// Keep finished checks if the batch times out. Leaving the page cancels the
// parent too, in which case nothing is written. A concurrent dismissal or
// removal takes precedence over the snapshot used to start the check.
func (p vodProfile) refreshFollows(parent, ctx context.Context, st tvbox.State, due vodFollows) (*vodFollows, int, error) {
	updates := make([]*vodFollow, len(due))
	var work sync.WaitGroup
	for worker := 0; worker < 3; worker++ {
		work.Go(func() {
			for i := worker; i < len(due) && ctx.Err() == nil; i += 3 {
				row := due[i]
				req, stop := context.WithTimeout(ctx, 12*time.Second)
				d, err := p.reopen(req, st, row.Ref)
				stop()
				if err != nil {
					continue
				}
				if changed, ok := row.updated(d, time.Now()); ok {
					updates[i] = &changed
				}
			}
		})
	}
	work.Wait()
	count := 0
	result, err := p.follows(parent, func(rows vodFollows) (vodFollows, error) {
		for i, update := range updates {
			if update == nil {
				continue
			}
			j := rows.index(update.Ref)
			if j < 0 || !rows[j].Checked.Equal(due[i].Checked) {
				continue
			}
			update.New += rows[j].New - due[i].New
			rows[j] = *update
			count++
		}
		return rows, nil
	})
	return result, count, err
}
