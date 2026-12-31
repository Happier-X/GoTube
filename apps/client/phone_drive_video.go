package main

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type pickedVideo struct{ URI, Name string }
type videoSelection struct {
	Files    []pickedVideo
	Selected int
	Overflow bool
}

// Only native picker results enter this list. Neither a route parameter nor a
// TVBox response can grant a content URI access to the player.
func (v videoSelection) videos() ([]pickedVideo, string) {
	if v.Overflow || v.Selected > 50 || len(v.Files) > 50 {
		return nil, "一次最多选 50 个视频，请重新选择"
	}
	var out []pickedVideo
	seen := map[string]bool{}
	for _, f := range v.Files {
		u, err := url.Parse(f.URI)
		if err != nil || !strings.HasPrefix(f.URI, "content://") || u.Host == "" || u.User != nil || u.Path == "" || len(f.URI) > 8192 || seen[f.URI] {
			continue
		}
		seen[f.URI] = true
		f.Name = strings.TrimSpace(strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
				return -1
			}
			return r
		}, f.Name))
		if f.Name == "" {
			f.Name = fmt.Sprintf("视频 %d", len(out)+1)
		}
		out = append(out, f)
	}
	if len(out) == 0 && v.Selected > 0 {
		return nil, "无法读取所选视频，请先在网盘中下载到本机再选择"
	}
	if len(out) < v.Selected {
		return out, "已跳过重复或无法读取的文件"
	}
	return out, ""
}

func (a *app) pairDriveButton(label, link string, allowed func() bool) {
	a.pairDriveVideo(label, link, allowed, func(uri string) {
		a.driveStream = uri
		a.router.Push("/drive-watch")
	})
}

func (a *app) pairDriveVideo(label, link string, allowed func() bool, play func(string)) {
	a.pairDriveAction(label, link, allowed, play, nil)
}

func (a *app) pairDriveAction(label, link string, allowed func() bool, play func(string), confirmed func()) {
	t := a.task()
	ui.Button(label).Style(touchStyle).Disabled(t.busy).OnClick(func() {
		if t.busy.Peek() || a.api.currentToken() == "" || (allowed != nil && !allowed()) {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 30*time.Minute)
		client := a.api
		view := ui.Current()
		retry := confirmed != nil
		go func() {
			var uri string
			err := mygo.Native(moonAndroidPlugin).Call(ctx, "pairDrive", map[string]any{"url": link, "allowRetry": retry}, &uri)
			view.Post(func() {
				defer cancel()
				if t.ctx.Err() != nil || a.api != client {
					if validDriveStream(uri) {
						releaseDriveStream(uri)
					}
					return
				}
				t.busy.Set(false)
				if err != nil || ctx.Err() != nil {
					t.status.Set("无法打开本机伴侣")
				}
				dispatchDriveResult(uri, err == nil && ctx.Err() == nil && client.currentToken() != "" && (allowed == nil || allowed()), play, confirmed, releaseDriveStream)
			})
		}()
	})
	t.feedback()
}

var privateDriveURI = regexp.MustCompile(`^content://com\.moontvplus\.(phone|mygo\.preview)\.gotube\.drive/[a-f0-9]{8}-[a-f0-9]{4}-4[a-f0-9]{3}-[89ab][a-f0-9]{3}-[a-f0-9]{12}$`)

func validDriveStream(raw string) bool { return privateDriveURI.MatchString(raw) }

func releaseDriveStream(uri string) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = mygo.Native(moonAndroidPlugin).Call(ctx, "releaseDrive", map[string]string{"uri": uri}, nil)
	}()
}

func (a *app) driveWatch() {
	uri := a.driveStream
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() { a.driveStreamPlayer(uri) })
}

func (a *app) driveStreamPlayer(uri string) {
	if !validDriveStream(uri) {
		ui.Text("本次播放已结束，请重新选择视频").Style(mutedStyle)
		return
	}
	ui.OnCleanup(func() {
		if a.driveStream == uri {
			a.driveStream = ""
		}
		releaseDriveStream(uri)
	})
	a.driveAndroidPlayer(uri, "网盘视频")
}

func (a *app) driveAndroidPlayer(uri, title string) {
	prefs := a.store.loadSettings()
	prefs.IntroSeconds, prefs.OutroSeconds = 0, 0
	chrome := libraryChrome(title)
	a.playVerifiedMedia(uri, 0, prefs, false, nil, chrome, func(videoState) {})
	a.driveTrackControls(chrome)
}

func (a *app) driveVideos() {
	t := a.task()
	var files []pickedVideo
	revision := ui.NewSignal(0)
	current := ui.NewSignal(-1)
	pick := func() {
		if t.busy.Peek() {
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 5*time.Minute)
		a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
			var selection videoSelection
			err := mygo.Native(moonAndroidPlugin).Call(ctx, "pickVideos", nil, &selection)
			next, msg := selection.videos()
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set("无法打开系统文件选择器，请重试")
					return
				}
				t.status.Set(msg)
				if len(next) > 0 {
					files = next
					if current.Peek() == 0 {
						revision.Set(revision.Peek() + 1)
					} else {
						current.Set(0)
					}
				}
			}
		})
	}
	ui.Column().Style(pageStyle, a.playPageStyle()).Children(func() {
		ui.Dynamic(func() {
			revision.Get()
			i := current.Get()
			if i >= 0 {
				f := files[i]
				a.driveAndroidPlayer(f.URI, f.Name)
			}
			ui.Show(func() bool { return !a.fullscreen.Get() }, func() {
				ui.ScrollView().Style(scrollBodyStyle).Children(func() {
					ui.Column().Style(s.Width(s.Fill), s.Gap(10), s.Padding(12)).Children(func() {
						if i < 0 {
							ui.Text("在系统文件列表中选择视频，长按可多选。找不到网盘时，请先在网盘应用里下载视频。").Style(mutedStyle)
						}
						ui.PrimaryButton("选择视频").Style(touchStyle).OnClick(pick)
						if i < 0 {
							ui.Text("本机网盘伴侣").Style(titleStyle)
							ui.Button("网盘目录与文件搜索").Style(touchStyle).OnClick(func() { a.router.Push("/drive-folders") })
							ui.Button("OpenList / WebDAV 媒体库").Style(touchStyle).OnClick(func() { a.router.Push("/tvbox-library") })
							ui.Button("网盘登录与分享播放").Style(touchStyle).OnClick(func() { a.router.Push("/drive-companion") })
							for _, home := range driveHomes {
								a.pairDriveButton(home.provider, home.link, nil)
							}
						}
						t.feedback()
						for j, file := range files {
							if i == j {
								ui.Text("正在播放 · " + file.Name).Style(titleStyle)
								continue
							}
							ui.Button(file.Name).Style(touchStyle).OnClick(func() { current.Set(j) })
						}
					})
				})
			})
		})
	})
}
