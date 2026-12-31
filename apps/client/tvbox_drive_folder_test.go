package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestDriveDirectoryScope(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "剧集"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"剧集/EP10.MKV", "剧集/ep2.mp4", "剧集/ep1.txt", "短片.mov", "EP23.webm"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("video"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	p := driveFolder{root: root, stack: []driveEntry{{ID: ".", Dir: true}}}
	if err := p.load(t.Context(), listDriveFolder); err != nil || len(p.Items) != 3 || !p.Items[0].Dir || p.Partial {
		t.Fatal(err, p.Items)
	}
	p.keyword = "eP"
	if err := p.load(t.Context(), listDriveFolder); err != nil || len(p.Items) != 3 || p.Items[0].Name != "ep2.mp4" || p.Items[0].parent != "剧集" || p.Items[1].Name != "EP10.MKV" {
		t.Fatal(err, p.Items)
	}
	p.stack = append(p.stack, driveEntry{ID: "剧集", Dir: true})
	if err := p.load(t.Context(), listDriveFolder); err != nil || len(p.Items) != 2 || p.Items[0].parent != "" {
		t.Fatal(err, p.Items)
	}
	if _, err := listDriveFolder(t.Context(), root, ".."); err == nil {
		t.Fatal("parent directory")
	}
	if _, err := serveDriveFile(t.Context(), root, "../outside.mp4"); err == nil {
		t.Fatal("file outside selection")
	}
	if _, err := serveDriveFile(t.Context(), root, p.Items[0].ID); err != nil {
		t.Fatal(err)
	}
	const tree = "content://cloud.example/tree/a%3Ab/document/"
	if !sameDriveTree(tree+"a%3Ab", tree+"a%3Ab%2Fx") {
		t.Fatal("child")
	}
	for _, wrong := range []string{"content://other/tree/a%3Ab/document/id", "content://cloud.example/tree/b/document/id", tree + "x?redirect=y", tree + "", tree + "x/y", "https://cloud.example/tree/a%3Ab/document/id"} {
		if sameDriveTree(tree+"a%3Ab", wrong) {
			t.Fatal("unrelated tree")
		}
	}
}

func TestDriveDirectoryLimits(t *testing.T) {
	p := driveFolder{root: "a", stack: []driveEntry{{ID: "a", Dir: true}}, keyword: "x"}
	calls := 0
	list := func(ctx context.Context, root, dir string) (driveListing, error) {
		calls++
		if dir == "b" {
			return driveListing{}, errCMS
		}
		rows := []driveEntry{{ID: "a", Dir: true}, {ID: "b", Dir: true}, {ID: "same", Name: "x.mp4"}}
		for i := range 100 {
			rows = append(rows, driveEntry{ID: fmt.Sprint(i), Dir: true})
		}
		return driveListing{Items: rows}, nil
	}
	if err := p.load(t.Context(), list); err != nil || !p.Partial || calls != 64 || len(p.Items) != 1 {
		t.Fatal(err, calls, p.Partial, len(p.Items))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := p.load(ctx, list); !errors.Is(err, context.Canceled) || calls != 64 {
		t.Fatal(err, calls)
	}
}

func TestVODManualQualityAndTracks(t *testing.T) {
	const base = "https://site.example"
	const first = "https://cdn.example/first.mp4"
	const second = "https://cdn.example/second.mp4"
	const third = "https://cdn.example/third.mp4"
	calls := 0
	p := testVOD(t, func(req *http.Request) string {
		calls++
		return `{"data":{"url":["原画","` + first + `",{"name":"高清","url":"` + second + `"},720,"` + third + `","https://pan.baidu.com/s/id?pwd=1234","https://cdn.example/first.mp4"],"subs":[{"name":"简中","url":"https://cdn.example/a.srt"},{"name":"bad","url":"file:///tmp/x"}]}}`
	})
	r, err := p.episodeResolver(t.Context(), &tvbox.LoadedConfig{}, vodPage{site: tvbox.Site{Type: tvbox.SiteT4, API: "https://t4.example/api"}}, "1", "a", tvbox.Episode{Name: "正片", URL: "id"})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	v, err := r.next(t.Context(), p, base, seen)
	if err != nil || v.media != first || len(r.choices) != 3 || r.choices[0].Name != "原画" || r.choices[1].Name != "高清" || r.choices[2].Name != "720" || len(v.tracks) != 1 || v.tracks[0].label != "简中" {
		t.Fatal(err, v, r.choices)
	}
	m := vodManager{task: mobileTask{busy: ui.NewSignal(false)}}
	tt := newTestUI(t, func() { ui.Column().Children(func() { m.qualityButtons(&vodRecovery{resolver: r}, ui.NewSignal(v)) }) }, 390, 844)
	if !tt.HasText("高清") || !tt.HasText("720") || strings.Contains(strings.Join(tt.Texts(), ""), "https:") {
		t.Error(tt.Texts())
	}
	tt.Close()
	if _, err = r.selectQuality(t.Context(), p, "https://other.example/p.mp4", base); !errors.Is(err, errVODParse) {
		t.Fatal(err)
	}
	next, err := r.selectQuality(t.Context(), p, second, base)
	if err != nil || next.media != second || len(next.tracks) != 1 {
		t.Fatal(err, next)
	}
	r.markSelected(second, seen)
	next, err = r.next(t.Context(), p, base, seen)
	if err != nil || next.media != third || calls != 1 {
		t.Fatal(err, next, calls)
	}
	if _, err = r.next(t.Context(), p, base, seen); !errors.Is(err, errVODParse) {
		t.Fatal(err)
	}
	if _, err = r.selectQuality(t.Context(), p, first, base); err != nil || calls != 1 {
		t.Fatal(err, calls)
	}
}

func TestDriveCaptionMenu(t *testing.T) {
	a := &app{fullscreen: ui.NewSignal(false)}
	chrome := libraryChrome("demo")
	chrome.subtitles.Set(parseSubtitles("00:00:01,000 --> 00:00:03,000\n字幕"))
	tt := newTestUI(t, func() {
		ui.Column().Children(func() { a.libraryTracks(chrome, []tvSubtitle{{label: "简中", url: "https://cdn.example/file.srt"}}) })
	}, 390, 844)
	defer tt.Close()
	if !tt.HasText("片源字幕 · 简中") || !tt.HasText("本地字幕") || tt.Click("关闭字幕") != nil || len(chrome.subtitles.Peek()) != 0 {
		t.Fatal(tt.Texts())
	}
}

func TestDriveFolderMKVPlayback(t *testing.T) {
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg required for synthetic MKV fixture")
	}
	root := t.TempDir()
	if err = os.WriteFile(filepath.Join(root, "text.srt"), []byte("1\n00:00:00,000 --> 00:00:01,000\nTest\n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-i", "text.srt", "-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "2:s", "-t", "10", "-c:v", "libx264", "-preset", "ultrafast", "-g", "48", "-c:a", "aac", "-c:s", "srt", "sample.mkv")
	cmd.Dir = root
	if data, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(data))
	}
	p := driveFolder{root: root, stack: []driveEntry{{ID: ".", Dir: true}}, keyword: "sample"}
	if err = p.load(t.Context(), listDriveFolder); err != nil || len(p.Items) != 1 {
		t.Fatal(err, p.Items)
	}
	source, err := serveDriveFile(t.Context(), root, p.Items[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
	stream, err := media.Open(t.Context(), client, source, 0)
	if err != nil || len(stream.Audio) != 2 || len(stream.Subtitles) != 1 {
		t.Fatal(err, stream)
	}
	for _, track := range stream.Audio {
		if track.TrackNum != stream.Active {
			changed, err := media.Open(t.Context(), client, source, track.TrackNum)
			if err != nil || changed.Active != track.TrackNum {
				t.Fatal("audio selection", err)
			}
		}
	}
}
