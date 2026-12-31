package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

type fakeEnginePanel struct {
	st        tvbox.CompanionStatus
	ops       []string
	cancelled bool
}

func (m *fakeEnginePanel) status() tvbox.CompanionStatus { return m.st }

func (m *fakeEnginePanel) run(ctx context.Context, op, source string, progress func(int64, int64)) (string, error) {
	m.ops = append(m.ops, op+source)
	switch op {
	case "check":
		return "发现新版 2.0", nil
	case "install":
		if source != "" {
			return "", errors.New("安装包校验失败")
		}
		if m.st.Installed {
			progress(1, 4)
			<-ctx.Done()
			m.cancelled = true
			return "", ctx.Err()
		}
		m.st = tvbox.CompanionStatus{Installed: true, JavaPath: "java", PackageVersion: "1.0"}
	case "start":
		m.st.Running = true
	case "stop":
		m.st.Running = false
	case "reset":
		return "已重置爬虫", nil
	}
	return "操作成功", nil
}

func TestEnginePanel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &fakeEnginePanel{}
		tt := newTestUI(t, func() {
			ui.Column().Children(func() {
				enginePanel(m, false, func() (string, error) { return "local.zip", nil })
			})
		}, 800, 420)
		defer tt.Close()
		synctest.Wait()
		tt.Frame()
		click := func(label, want string) {
			t.Helper()
			if err := tt.Click(label); err != nil {
				t.Fatal(label, err, tt.Texts())
			}
			synctest.Wait()
			tt.Frame()
			if !tt.HasText(want) {
				t.Fatalf("after %q expected %q in %v", label, want, tt.Texts())
			}
		}
		click("本机引擎管理", "一键安装")
		click("从文件安装", "安装包校验失败")
		click("一键安装", "已停止 · 1.0")
		click("启动引擎", "运行中 · 1.0")
		click("重置爬虫", "已重置爬虫")
		click("停止引擎", "启动引擎")
		click("检查更新", "发现新版 2.0")
		click("更新引擎", "正在读取安装包 25%")
		click("取消操作", "操作已取消")
		if !m.cancelled || !slices.Equal(m.ops, []string{"installlocal.zip", "install", "start", "reset", "stop", "check", "install"}) {
			t.Fatal(m.ops, m.cancelled)
		}
	})
}

func TestSelfManagedEnginePanel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &fakeEnginePanel{st: tvbox.CompanionStatus{Installed: true, JavaPath: "java"}}
		tt := newTestUI(t, func() {
			ui.Column().Children(func() { enginePanel(m, true, nil) })
		}, 800, 420)
		defer tt.Close()
		synctest.Wait()
		tt.Frame()
		if !slices.Equal(m.ops, []string{"check"}) || !tt.HasText("发现新版 2.0") {
			t.Fatal(m.ops, tt.Texts())
		}
		if err := tt.Click("本机引擎管理"); err != nil || tt.HasExactText("从文件安装") || tt.HasExactText("更新引擎") || !tt.HasExactText("启动引擎") {
			t.Fatal(err, tt.Texts())
		}
		if !tt.HasText("GOTUBE_T3_DIR") {
			t.Fatal(tt.Texts())
		}
	})
}

func TestEnginePanelLeaveDuringInstall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &fakeEnginePanel{st: tvbox.CompanionStatus{Installed: true, JavaPath: "java"}}
		tt := newTestUI(t, func() {
			ui.Column().Children(func() {
				enginePanel(m, false, func() (string, error) { return "", nil })
			})
		}, 800, 420)
		synctest.Wait()
		tt.Frame()
		for _, label := range []string{"本机引擎管理", "从文件安装", "更新引擎"} {
			if err := tt.Click(label); err != nil {
				t.Fatal(err, tt.Texts())
			}
			synctest.Wait()
			tt.Frame()
		}
		tt.Close()
		synctest.Wait()
		// Dismissing the file picker must never start an online install.
		if !m.cancelled || !slices.Equal(m.ops, []string{"check", "install"}) {
			t.Fatal(m.ops, m.cancelled)
		}
	})
}
