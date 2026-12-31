package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Match the upstream line aliases only to a known official homepage. A flag
// cannot supply the URL or trigger an automatic sign-in.
func driveHomeForLine(flag string) (driveShare, bool) {
	if !tvbox.NetdiskLine(flag) {
		return driveShare{}, false
	}
	for _, home := range driveHomes {
		if tvbox.MatchesPanApp(flag, home.provider) {
			return home, true
		}
	}
	return driveShare{}, false
}

func (a *app) driveTargetButtons(target driveShare, share bool, allowed func() bool, file *ui.Signal[string]) {
	a.driveTargetActions(target, share, allowed, file, nil)
}

func (a *app) driveTargetActions(target driveShare, share bool, allowed func() bool, file *ui.Signal[string], retry func()) {
	label := "登录" + target.provider
	if share {
		label = "用本机伴侣打开" + target.provider
	}
	if retry != nil {
		label = "重新扫码 · " + target.provider
	}
	if runtime.GOOS == "android" || retry != nil {
		a.driveLoginButton(label, target, allowed, func(uri string) { file.Set(uri) }, retry)
	} else if runtime.GOOS == "windows" {
		a.desktopDriveButton(target, allowed)
	}
	if !share && runtime.GOOS == "android" {
		return
	}
	if share {
		label = "在网盘应用或浏览器打开" + target.provider
	} else if runtime.GOOS == "windows" {
		label = "在浏览器登录" + target.provider
	}
	view := ui.Current()
	t := a.task()
	ui.Button(label).Style(touchStyle).OnClick(func() {
		if a.api.currentToken() == "" || (allowed != nil && !allowed()) {
			return
		}
		t.status.Set("")
		view.OpenURLThen(target.link, func(err error) {
			if err != nil && t.ctx.Err() == nil {
				t.status.Set("无法打开网盘，请检查系统浏览器设置")
			}
		})
	})
	t.feedback()
}

func driveShareInput(address *ui.Signal[string], open func(driveShare)) {
	checked := ui.NewSignal(driveShare{})
	issue := ui.NewSignal("")
	ui.Text("打开分享链接").Style(titleStyle)
	ui.Text("支持夸克、UC、阿里、百度和 115 的 HTTPS 分享链接。请只粘贴链接，提取码可在官网填写。").Style(mutedStyle)
	ui.TextInput(address).Autocorrect(false).Password(true).Placeholder("https://…/s/…").Label("网盘分享链接").Style(s.Width(s.Fill))
	ui.Button("识别分享链接").Style(primaryStyle).OnClick(func() {
		target, ok := parseDriveShare(address.Peek())
		checked.Set(target)
		if !ok {
			issue.Set("未识别到支持的网盘分享链接，请检查域名和分享路径")
			return
		}
		issue.Set("")
		address.Set("")
	})
	ui.Show(func() bool { return issue.Get() != "" }, func() { ui.Text(issue).Style(dangerStyle) })
	ui.Dynamic(func() {
		share := checked.Get()
		if share.link == "" || address.Get() != "" {
			return
		}
		ui.Text("已识别" + share.provider + "。打开时会一并发送链接内的提取码。").Style(mutedStyle)
		open(share)
		ui.Button("清除分享").Style(touchStyle).OnClick(func() { checked.Set(driveShare{}) })
	})
}

func (a *app) pickDriveFileButton(file *ui.Signal[string]) {
	t := a.task()
	pick := func() {
		if t.busy.Peek() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, stop := context.WithTimeout(t.ctx, 5*time.Minute)
		a.runRequest(ctx, stop, func(ctx context.Context, _ *apiClient) func() {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择已下载或同步的视频", Filters: []mygo.FileFilter{{Name: "视频", Extensions: []string{"mp4", "m4v", "webm", "mov", "mkv"}}}})
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set("无法打开文件选择器")
					return
				}
				if len(paths) == 1 {
					file.Set(paths[0])
				}
			}
		})
	}
	ui.Button("播放已下载或同步的视频").Style(touchStyle).Disabled(t.busy).OnClick(pick)
	t.feedback()
}

func (a *app) selectedDrivePlayer(file *ui.Signal[string], path, back string) {
	if runtime.GOOS == "android" {
		a.driveStreamPlayer(path)
	} else {
		a.driveDesktopPlayer("", path)
	}
	ui.Show(func() bool { return !a.fullscreen.Get() }, func() { ui.Button(back).Style(touchStyle).OnClick(func() { file.Set("") }) })
}

func (a *app) driveCompanion() {
	address := ui.NewSignal("")
	file := ui.NewSignal("")
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		if runtime.GOOS != "android" {
			a.backButton()
		}
		ui.Dynamic(func() {
			if path := file.Get(); path != "" {
				a.selectedDrivePlayer(file, path, "返回网盘伴侣")
				return
			}
			vodScroll(func() {
				ui.Button("网盘目录与文件搜索").Style(primaryStyle).OnClick(func() { a.router.Push("/drive-folders") })
				ui.Button("OpenList / WebDAV 媒体库").Style(touchStyle).OnClick(func() { a.router.Push("/tvbox-library") })
				driveShareInput(address, func(share driveShare) { a.driveTargetButtons(share, true, nil, file) })
				if runtime.GOOS == "android" {
					ui.Button("从网盘或本机选视频").Style(touchStyle).OnClick(func() { a.router.Push("/drive-video") })
				} else if runtime.GOOS == "windows" {
					a.pickDriveFileButton(file)
				}
				ui.Text("网盘登录").Style(titleStyle)
				if runtime.GOOS == "android" {
					ui.Text("在伴侣内使用官网登录。打开分享后可点「官网登录」，登录完成点「返回分享」。关闭窗口后解除配对。登录信息不交给片源插件。").Style(mutedStyle)
				} else {
					ui.Text("可在 GoTube 独立窗口或系统浏览器中登录和查看分享。独立窗口关闭后清除本次配对，登录信息不会交给片源插件。").Style(mutedStyle)
				}
				for _, home := range driveHomes {
					a.driveTargetButtons(home, false, nil, file)
				}
			})
		})
	})
}

func driveMIME(path string) string {
	return map[string]string{".mp4": "video/mp4", ".m4v": "video/mp4", ".mov": "video/quicktime", ".webm": "video/webm", ".mkv": "video/x-matroska"}[strings.ToLower(filepath.Ext(path))]
}

// Serve only the selected file handle, never a path from an HTTP request.
func serveDriveFile(ctx context.Context, root, path string) (string, error) {
	mime := driveMIME(path)
	if root == "" {
		root, path = filepath.Split(path)
	}
	if mime == "" || !localDriveRoot(root) || !filepath.IsLocal(path) {
		return "", errors.New("请选择本机视频文件")
	}
	return serveLocalVideo(ctx, root, path, mime, "", 0)
}

func serveLocalVideo(ctx context.Context, root, path, mime, playlist string, size int64) (string, error) {
	f, err := os.OpenInRoot(root, path)
	if err != nil {
		return "", errors.New("无法读取视频，请确认文件已下载")
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 || size > 0 && info.Size() != size {
		f.Close()
		return "", errors.New("所选文件不可播放")
	}
	base, err := media.ServeLocal(ctx, newCMSHTTP(), "live", func(w http.ResponseWriter, r *http.Request, leaf string) {
		if leaf == "stream.m3u8" && playlist != "" && ctx.Err() == nil {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
			w.Header().Set("Cache-Control", "no-store")
			http.ServeContent(w, r, "", info.ModTime(), strings.NewReader(playlist))
			return
		}
		if leaf != "stream" || ctx.Err() != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", mime)
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", info.ModTime(), io.NewSectionReader(f, 0, info.Size()))
	})
	if err != nil {
		f.Close()
		return "", errors.New("无法打开本机视频")
	}
	context.AfterFunc(ctx, func() { f.Close() })
	if playlist != "" {
		return base + "stream.m3u8", nil
	}
	return base + "stream", nil
}

func (a *app) driveDesktopPlayer(root, path string) {
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	source, issue := ui.NewSignal(""), ui.NewSignal("")
	store := a.store
	var prefs settings
	a.runRequest(life, func() {}, func(ctx context.Context, _ *apiClient) func() {
		url, err := serveDriveFile(ctx, root, path)
		settings := store.loadSettings()
		return func() {
			if err != nil {
				issue.Set(err.Error())
				return
			}
			prefs = settings
			prefs.IntroSeconds, prefs.OutroSeconds = 0, 0
			source.Set(url)
		}
	})
	ui.Dynamic(func() {
		if url := source.Get(); url != "" {
			chrome := libraryChrome(filepath.Base(path))
			if strings.EqualFold(filepath.Ext(path), ".mkv") {
				// Only the loopback URL just created for this file can reach this client.
				a.mkvPlayerWithClient(url, 0, prefs, nil, chrome, func(videoState) {}, localVideoClient)
			} else {
				a.playResolvedMedia(url, 0, prefs, false, nil, chrome, func(videoState) {})
			}
			a.driveTrackControls(chrome)
		} else if issue.Get() != "" {
			ui.Text(issue).Style(dangerStyle)
		} else {
			ui.Text("正在打开视频…").Style(mutedStyle)
		}
	})
}
