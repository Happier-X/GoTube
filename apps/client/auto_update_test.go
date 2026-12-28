package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"os"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestReleaseRouteRecovery(t *testing.T) {
	apk := bytes.Repeat([]byte("x"), probeBytes+500)
	m := releaseManifest{Size: int64(len(apk)), SHA256: fmt.Sprintf("%x", sha256.Sum256(apk))}
	source := releaseProbe{address: websiteAPKURL}
	for _, mode := range []string{"stall", "rejected", "corrupt", "bad full"} {
		t.Run(mode, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "*.apk")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if mode != "bad full" {
				if _, err = f.Write(apk[:probeBytes]); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			client := &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
				calls++
				if calls > 2 {
					t.Fatal("unbounded retry")
				}
				if calls == 2 {
					if req.Header.Get("Range") != "" {
						t.Fatal("expected clean restart")
					}
					return updateResponse(200, string(apk)), nil
				}
				switch mode {
				case "stall":
					<-req.Context().Done()
					return nil, req.Context().Err()
				case "rejected":
					return updateResponse(416, ""), nil
				case "corrupt":
					r := updateResponse(206, string(bytes.Repeat([]byte("y"), 500)))
					r.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", probeBytes, m.Size-1, m.Size))
					return r, nil
				default:
					return updateResponse(200, string(bytes.Repeat([]byte("z"), len(apk)))), nil
				}
			})}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			err = downloadFromSource(ctx, client, m, source, f, func(string, int64) {}, mode == "stall", 25*time.Millisecond)
			switch mode {
			case "stall":
				info, statErr := f.Stat()
				if statErr != nil || info.Size() != probeBytes || !errors.Is(err, context.Canceled) || ctx.Err() != nil {
					t.Fatal(err, statErr)
				}
			case "bad full":
				if calls != 1 || !errors.Is(err, errUpdateIntegrity) {
					t.Fatal(calls, err)
				}
			default:
				if calls != 2 || err != nil || !releaseFileValid(ctx, f.Name(), m) {
					t.Fatal(calls, err)
				}
			}
		})
	}
}

func TestReleaseResume(t *testing.T) {
	apk := bytes.Repeat([]byte("0123456789"), 60000)
	m := releaseManifest{Version: "1.9.60", VersionCode: 72, Size: int64(len(apk)), SHA256: fmt.Sprintf("%x", sha256.Sum256(apk))}
	const offset = probeBytes + 137
	for _, mode := range []string{"resume", "restart", "wrong range", "corrupt"} {
		t.Run(mode, func(t *testing.T) {
			f, err := os.CreateTemp(t.TempDir(), "*.apk")
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			if _, err = f.Write(apk[:offset]); err != nil {
				t.Fatal(err)
			}
			client := &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Header.Get("Range") != fmt.Sprintf("bytes=%d-", offset) {
					t.Fatal("missing resume offset")
				}
				if mode == "restart" {
					return updateResponse(200, string(apk)), nil
				}
				rest := bytes.Clone(apk[offset:])
				if mode == "corrupt" {
					rest[0]++
				}
				start := offset
				if mode == "wrong range" {
					start++
				}
				r := updateResponse(206, string(rest))
				r.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(apk)-1, len(apk)))
				return r, nil
			})}
			var last int64
			err = fetchReleaseAPK(t.Context(), client, m, releaseProbe{address: websiteAPKURL}, f, func(_ string, n int64) { last = n })
			success := mode == "resume" || mode == "restart"
			if (err == nil) != success || releaseFileValid(t.Context(), f.Name(), m) != success {
				t.Fatal(mode, err)
			}
			if success && last != m.Size {
				t.Fatal(last)
			}
			if mode == "corrupt" {
				info, err := f.Stat()
				if err != nil || info.Size() != 0 {
					t.Fatal("invalid partial was retained")
				}
			}
		})
	}
}

func TestAndroidUpdatePreferenceAndStartup(t *testing.T) {
	a := &app{store: &deviceStore{dir: t.TempDir()}, update: newReleaseUpdateUI()}
	st := &a.update
	m := releaseManifest{Version: "1.9.60", VersionCode: 72, Size: 78168273, SHA256: updateTestHash}
	if !st.acceptRelease(m, "", true) || st.prompt.Peek() {
		t.Fatal("automatic startup must be silent")
	}
	if st.acceptRelease(m, "release.apk", true) || st.file.Peek() == "" {
		t.Fatal("must reuse verified file")
	}
	if st.acceptRelease(m, "", false) || st.prompt.Peek() {
		t.Fatal("manual check should not trigger download")
	}
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	st.automatic = true
	st.cancel = stop
	a.saveAutoUpdate(false)
	if ctx.Err() == nil || !a.store.loadSettings().DisableAutoUpdate {
		t.Fatal("must cancel and remember")
	}
	if st.acceptRelease(m, "", true) || !st.prompt.Peek() {
		t.Fatal("prompt for manual approval")
	}
	if st.acceptRelease(releaseManifest{}, "", true) || st.prompt.Peek() {
		t.Fatal("no release")
	}
	st.automatic = false
	manual, cancel := context.WithCancel(t.Context())
	defer cancel()
	st.cancel = cancel
	a.saveAutoUpdate(true)
	a.saveAutoUpdate(false)
	if manual.Err() != nil {
		t.Fatal("manual download must continue")
	}
}

func TestReleasePanelStates(t *testing.T) {
	a := &app{update: newReleaseUpdateUI(), store: &deviceStore{dir: t.TempDir()}}
	st := &a.update
	st.current.Set("1.9.59")
	st.acceptRelease(releaseManifest{Version: "1.9.60", VersionCode: 72, Size: 78168273, SHA256: updateTestHash, notes: "优化播放页面"}, "", false)
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(ui.DarkTheme().WithAccent(videoAccent))
		ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(10)).Children(a.releaseUpdateControls)
	}, 320, 680)
	defer tt.Close()
	tt.Advance(time.Second)
	capturePhone(t, tt, "auto-update")
	if err := tt.Click("自动更新"); err != nil || st.auto.Peek() || !a.store.loadSettings().DisableAutoUpdate {
		t.Fatal(err)
	}
	if !tt.HasText("下载更新") {
		t.Fatal(tt.Texts())
	}
	canceled := false
	st.cancel = func() { canceled = true }
	st.downloading.Set(true)
	st.progress.Set(.55)
	tt.Advance(time.Second)
	if err := tt.Click("取消下载"); err != nil || !canceled {
		t.Fatal(err)
	}
	st.downloading.Set(false)
	st.file.Set("release.apk")
	tt.Advance(time.Second)
	if !tt.HasText("安装更新") || !tt.HasText("重新下载") {
		t.Fatal(tt.Texts())
	}
}

func TestReleaseStartupDialog(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	prefs := store.loadSettings()
	prefs.DisableAutoUpdate = true
	if err := store.saveSettings(prefs); err != nil {
		t.Fatal(err)
	}
	a := &app{store: store, update: newReleaseUpdateUI()}
	st := &a.update
	st.current.Set("1.9.59")
	tt := ui.NewTester(func() {
		ui.Current().SetTheme(ui.DarkTheme().WithAccent(videoAccent))
		a.startReleaseUpdates()
	}, 320, 640)
	defer tt.Close()
	if st.auto.Peek() {
		t.Fatal("startup ignored saved preference")
	}
	st.acceptRelease(releaseManifest{Version: "1.9.60", VersionCode: 72, Size: 78168273, SHA256: updateTestHash, notes: "优化播放页面"}, "", true)
	tt.Advance(time.Second)
	capturePhone(t, tt, "update-prompt")
	if !tt.HasText("立即更新") {
		t.Fatal(tt.Texts())
	}
	if err := tt.Click("稍后再说"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if st.prompt.Peek() || st.busy.Peek() || st.release.Peek().Version == "" {
		t.Fatal("dismissal must keep update available")
	}
}
