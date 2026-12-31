package main

import (
	"context"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// IDs come exclusively from the system picker and its child listings.
// Windows uses root-relative filenames. Android uses tree document URIs.
type driveEntry struct {
	ID, Name string
	Dir      bool
	parent   string
}
type driveListing struct {
	Items   []driveEntry
	Partial bool
}
type driveFolder struct {
	root    string
	stack   []driveEntry
	keyword string
	driveListing
}

func localDriveRoot(root string) bool {
	return filepath.IsAbs(root) && !strings.HasPrefix(filepath.ToSlash(root), "//")
}

func sameDriveTree(root, id string) bool {
	tree := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > 8192 || u.Scheme != "content" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
			return ""
		}
		parts := strings.Split(u.EscapedPath(), "/")
		if len(parts) != 5 || parts[1] != "tree" || parts[2] == "" || parts[3] != "document" || parts[4] == "" {
			return ""
		}
		return u.Host + "/" + parts[2]
	}
	key := tree(root)
	return key != "" && key == tree(id)
}

func pickDriveFolder(ctx context.Context) (*driveFolder, error) {
	var root string
	dir := driveEntry{ID: ".", Name: "所选目录", Dir: true}
	if runtime.GOOS == "android" {
		err := mygo.Native(moonAndroidPlugin).Call(ctx, "pickDriveFolder", nil, &root)
		if err != nil || root == "" {
			return nil, err
		}
		if !sameDriveTree(root, root) {
			return nil, errCMS
		}
		dir.ID = root
	} else {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择已同步的视频目录", Directory: true})
		if err != nil || len(paths) != 1 {
			return nil, err
		}
		root = paths[0]
		if !localDriveRoot(root) {
			return nil, errCMS
		}
		dir.Name = filepath.Base(root)
	}
	return &driveFolder{root: root, stack: []driveEntry{dir}}, nil
}

func listDriveFolder(ctx context.Context, root, dir string) (driveListing, error) {
	var out driveListing
	if runtime.GOOS == "android" {
		if !sameDriveTree(root, dir) {
			return out, errCMS
		}
		err := mygo.Native(moonAndroidPlugin).Call(ctx, "listDriveFolder", map[string]string{"dir": dir}, &out)
		out.Items = slices.DeleteFunc(out.Items, func(e driveEntry) bool { return !sameDriveTree(root, e.ID) || e.Name == "" })
		return out, err
	}
	if !localDriveRoot(root) || !filepath.IsLocal(dir) {
		return out, errCMS
	}
	f, err := os.OpenInRoot(root, dir)
	if err != nil {
		return out, err
	}
	defer f.Close()
	entries, err := f.ReadDir(2001)
	if err != nil && !errors.Is(err, io.EOF) {
		return out, err
	}
	out.Partial = len(entries) > 2000
	for _, e := range entries[:min(len(entries), 2000)] {
		if e.Type()&os.ModeSymlink != 0 || !e.IsDir() && (!e.Type().IsRegular() || driveMIME(e.Name()) == "") {
			continue
		}
		out.Items = append(out.Items, driveEntry{ID: filepath.Join(dir, e.Name()), Name: e.Name(), Dir: e.IsDir()})
	}
	return out, nil
}

// Walk breadth first only on explicit search. Bound provider queries, results
// and pending work, including for document providers with cyclic listings.
func (p *driveFolder) load(ctx context.Context, list func(context.Context, string, string) (driveListing, error)) error {
	p.driveListing = driveListing{}
	q := strings.ToLower(strings.TrimSpace(p.keyword))
	queue := []driveEntry{p.stack[len(p.stack)-1]}
	seen := map[string]bool{queue[0].ID: true}
	for i := 0; i < len(queue); i++ {
		if ctx.Err() != nil {
			if i == 0 || ctx.Err() == context.Canceled {
				return ctx.Err()
			}
			p.Partial = true
			break
		}
		dir := queue[i]
		batch, err := list(ctx, p.root, dir.ID)
		if err != nil {
			if i == 0 {
				return err
			}
			p.Partial = true
			continue
		}
		p.Partial = p.Partial || batch.Partial
		for _, e := range batch.Items {
			if seen[e.ID] {
				continue
			}
			if e.Dir && q != "" {
				if len(queue) < 64 {
					seen[e.ID] = true
					e.parent = strings.Trim(dir.parent+"/"+e.Name, "/")
					queue = append(queue, e)
				} else {
					p.Partial = true
				}
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(e.Name), q) {
				continue
			}
			if q != "" && len(p.Items) >= 500 {
				p.Partial = true
				break
			}
			seen[e.ID] = true
			e.parent = dir.parent
			p.Items = append(p.Items, e)
		}
		if q != "" && len(p.Items) >= 500 {
			p.Partial = true
			break
		}
	}
	slices.SortStableFunc(p.Items, func(a, b driveEntry) int {
		if a.Dir != b.Dir {
			if a.Dir {
				return -1
			}
			return 1
		}
		if tvbox.LibraryNameLess(a.Name, b.Name) {
			return -1
		}
		if tvbox.LibraryNameLess(b.Name, a.Name) {
			return 1
		}
		return 0
	})
	return nil
}

func (a *app) driveFolders() {
	t := a.task()
	page := ui.NewSignal[*driveFolder](nil)
	play := ui.NewSignal[*driveEntry](nil)
	query := ui.NewSignal("")
	limit := ui.NewSignal(50)
	var cancel context.CancelFunc
	load := func(next *driveFolder) {
		if t.busy.Peek() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, stop := context.WithCancel(t.ctx)
		cancel = stop
		a.runRequest(t.ctx, stop, func(_ context.Context, _ *apiClient) func() {
			var err error
			if next == nil {
				next, err = pickDriveFolder(ctx)
			}
			if next != nil && err == nil && ctx.Err() == nil {
				work, done := context.WithTimeout(ctx, 25*time.Second)
				err = next.load(work, listDriveFolder)
				done()
			}
			return func() {
				t.busy.Set(false)
				if ctx.Err() != nil {
					t.status.Set("操作已取消")
					return
				}
				if err != nil {
					t.status.Set("无法读取目录，请检查网盘连接和所选文件夹权限")
					return
				}
				if next != nil {
					query.Set(next.keyword)
					limit.Set(50)
					page.Set(next)
				}
			}
		})
	}
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		a.backButton()
		ui.Dynamic(func() {
			p := page.Get()
			if e := play.Get(); e != nil {
				if runtime.GOOS == "android" {
					a.driveAndroidPlayer(e.ID, e.Name)
				} else {
					a.driveDesktopPlayer(p.root, e.ID)
				}
				ui.Show(func() bool { return !a.fullscreen.Get() }, func() { ui.Button("返回文件列表").Style(touchStyle).OnClick(func() { play.Set(nil) }) })
				return
			}
			vodScroll(func() {
				ui.Text("仅浏览你选择的网盘或本机文件夹。搜索会读取当前目录和子目录的文件名。目录列表仅在本页保留。").Style(mutedStyle)
				ui.Button("选择文件夹").Style(primaryStyle).Disabled(t.busy).OnClick(func() { load(nil) })
				ui.Show(t.busy, func() { ui.Button("取消读取").Style(touchStyle).OnClick(func() { cancel() }) })
				t.feedback()
				if p == nil {
					return
				}
				var names []string
				for _, dir := range p.stack {
					names = append(names, dir.Name)
				}
				ui.Text(strings.Join(names, " / ")).Style(titleStyle)
				ui.TextInput(query).Placeholder("按文件名搜索视频").Style(s.Width(s.Fill))
				open := func(stack []driveEntry, keyword string) {
					load(&driveFolder{root: p.root, stack: stack, keyword: keyword})
				}
				ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
					ui.Button("搜索").Style(touchStyle).Disabled(t.busy).OnClick(func() { open(p.stack, strings.TrimSpace(query.Peek())) })
					ui.Button("刷新").Style(touchStyle).Disabled(t.busy).OnClick(func() { open(p.stack, p.keyword) })
					if p.keyword != "" {
						ui.Button("返回目录").Style(touchStyle).Disabled(t.busy).OnClick(func() { open(p.stack, "") })
					} else if len(p.stack) > 1 {
						ui.Button("上一级").Style(touchStyle).Disabled(t.busy).OnClick(func() { open(p.stack[:len(p.stack)-1], "") })
					}
				})
				if p.Partial {
					ui.Text("只读取到部分文件，请刷新或进入子目录后重试").Style(mutedStyle)
				}
				if len(p.Items) == 0 {
					ui.Text("没有找到目录或视频").Style(mutedStyle)
				}
				ui.Dynamic(func() {
					n := min(limit.Get(), len(p.Items))
					for _, e := range p.Items[:n] {
						name := e.Name
						if e.Dir {
							name = "目录 · " + name
						} else if e.parent != "" {
							name = e.parent + " / " + name
						}
						ui.Button(name).Style(touchStyle).Disabled(t.busy).OnClick(func() {
							if e.Dir {
								open(append(slices.Clone(p.stack), e), "")
							} else {
								play.Set(&e)
							}
						})
					}
					if n < len(p.Items) {
						ui.Button("显示更多").Style(touchStyle).OnClick(func() { limit.Set(n + 50) })
					}
				})
			})
		})
	})
}
