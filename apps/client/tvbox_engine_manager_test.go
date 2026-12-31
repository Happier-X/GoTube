package main

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestEngineManagerSelfManaged(t *testing.T) {
	// A protected directory must be rejected before any network or file I/O.
	m := &engineManager{custom: true}
	for _, source := range []string{"", filepath.Join(t.TempDir(), "engine.zip")} {
		if _, err := m.run(t.Context(), "install", source, nil); err == nil || !strings.Contains(err.Error(), "自管") {
			t.Fatalf("self-managed install %q: %v", source, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := m.run(ctx, "start", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestWindowsEngineManagerLifecycle(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows companion")
	}
	for _, tool := range []string{"javac", "jar", "java"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("JDK required")
		}
	}
	root := t.TempDir()
	if out, err := exec.Command("javac", "-d", root, "testdata/spider/LocalEngineProbe.java").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	if out, err := exec.Command("jar", "--create", "--file", filepath.Join(root, "companion-service.jar"), "--main-class", "LocalEngineProbe", "-C", root, "LocalEngineProbe.class").CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	t.Setenv("GOTUBE_T3_DIR", root)
	api := newAPIClient("https://site.example", "")
	api.direct = newDesktopCatalog()
	m, e := newEngineManager(api)
	if m == nil || e == nil {
		t.Fatal("engine manager missing")
	}
	defer e.close()
	if !m.custom || !m.ready() || m.status().Running || e.manager != m {
		t.Fatalf("initial status: %+v", m.status())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	run := func(op string, running bool) {
		t.Helper()
		if _, err := m.run(ctx, op, "", nil); err != nil {
			t.Fatal(op, err)
		}
		if st := m.status(); st.Running != running || !st.Installed {
			t.Fatalf("%s: %+v", op, st)
		}
	}
	run("start", true)
	before := m.status()
	if before.Version != "test" || before.Port == 0 {
		t.Fatal(before)
	}
	api.direct.plan = &cmsPlan{Version: 1}
	run("reset", true)
	if api.direct.plan != nil || m.status().Port != before.Port {
		t.Fatal("reset must clear the site plan and retain the same JVM")
	}
	run("stop", false)
	run("start", true)
	e.close()
	if m.status().Running {
		t.Fatal("closing playback left the manager's JVM running")
	}
}
