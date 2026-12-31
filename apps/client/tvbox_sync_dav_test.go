package main

import (
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func testSyncDAV(t *testing.T) syncDAV {
	t.Helper()
	return newSyncDAV(syncDAVConfig{"https://dav.example.com/backup/", "reader", "private-pass"}, filepath.Join(t.TempDir(), phoneKey("site", "one")))
}

func TestSyncDAVConfig(t *testing.T) {
	d := testSyncDAV(t)
	store := fakeDiscoverSecrets{}
	if err := d.config.save(store, d.dir); err != nil {
		t.Fatal(err)
	}
	same := filepath.Join(t.TempDir(), phoneKey("site", "one"))
	if c, err := loadSyncDAV(store, same); err != nil || c != d.config {
		t.Fatal("failed to retrieve profile credentials")
	}
	for _, dir := range []string{phoneKey("site", "two"), phoneKey("other", "one")} {
		if _, err := loadSyncDAV(store, dir); err == nil || syncDAVKey(dir) == syncDAVKey(same) {
			t.Fatal("profile collision")
		}
	}
	for _, base := range []string{"http://dav.example.com", "https://127.0.0.1/", "https://192.168.1.1/", "https://dav.example.com:8888", "https://x:y@dav.example.com", "https://dav.example.com/?token=z", "https://dav.example.com/#", "https://dav.example.com/a/%2e%2e", "https://dav.example.com/a%2fb"} {
		c := d.config
		c.Base = base
		if err := c.save(store, d.dir); err == nil {
			t.Errorf("accepted %s", base)
		}
	}
}

func TestSyncDAVConditionalWrites(t *testing.T) {
	d := testSyncDAV(t)
	requests := 0
	d.client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		requests++
		user, pass, ok := r.BasicAuth()
		if !ok || user != d.config.User || pass != d.config.Password || r.Header.Get("Cookie") != "" ||
			r.URL.String() != d.config.Base+"gotube-tvbox-sync-"+phoneKey("site", "one")+".json" {
			t.Fatal("unexpected endpoint or credentials")
		}
		switch requests {
		case 1:
			if r.Method != "GET" {
				t.Fatal(r.Method)
			}
			return updateResponse(404, ""), nil
		case 2:
			raw, _ := io.ReadAll(r.Body)
			if r.Method != "PUT" || r.Header.Get("If-None-Match") != "*" || r.Header.Get("If-Match") != "" || string(raw) != "new" {
				t.Fatal("unsafe creation")
			}
			return updateResponse(201, ""), nil
		case 3:
			res := updateResponse(200, "old")
			res.Header.Set("ETag", `"abc"`)
			return res, nil
		default:
			if r.Method != "PUT" || r.Header.Get("If-Match") != `"abc"` || r.Header.Get("If-None-Match") != "" {
				t.Fatal("unsafe replacement")
			}
			return updateResponse(412, d.config.Password), nil
		}
	})
	ctx := t.Context()
	raw, version, err := d.get(ctx)
	if err != nil || version.exists || raw != nil {
		t.Fatal(version, err)
	}
	if err := d.put(ctx, []byte("new"), version); err != nil {
		t.Fatal(err)
	}
	raw, version, err = d.get(ctx)
	if err != nil || !version.exists || string(raw) != "old" {
		t.Fatal(version, err)
	}
	if err := d.put(ctx, []byte("replace"), version); err == nil || !strings.Contains(err.Error(), "重新预览") || strings.Contains(err.Error(), d.config.Password) {
		t.Fatal("expected sanitized conflict")
	}
	for _, tag := range []string{"", "*", `W/"weak"`, `"a", "b"`, "\"a\nb\""} {
		if err := d.put(ctx, raw, syncDAVVersion{true, tag}); err == nil {
			t.Fatal("accepted", tag)
		}
	}
	if requests != 4 {
		t.Fatal("issued extra requests", requests)
	}
}

func TestSyncDAVReadSafety(t *testing.T) {
	d := testSyncDAV(t)
	for _, mode := range []string{"redirect", "oversize", "error"} {
		requests := 0
		d.client.Transport = updateRoundTrip(func(*http.Request) (*http.Response, error) {
			requests++
			switch mode {
			case "redirect":
				r := updateResponse(307, "")
				r.Header.Set("Location", "https://another.example.com/")
				return r, nil
			case "oversize":
				return updateResponse(200, strings.Repeat("x", tvbox.BackupMaxBytes+1)), nil
			}
			return nil, errors.New(d.config.Password)
		})
		if _, _, err := d.get(t.Context()); err == nil || requests != 1 || strings.Contains(err.Error(), d.config.Password) {
			t.Fatal(mode, requests)
		}
	}
}

func TestSyncDAVRoundTrip(t *testing.T) {
	for _, mode := range []string{"merge", "remote-conflict", "local-change"} {
		t.Run(mode, func(t *testing.T) {
			dav := testSyncDAV(t)
			p := vodProfile{dir: dav.dir}
			w := tvbox.NewStore(filepath.Join(p.dir, "watch"))
			st := tvbox.State{
				Subscriptions: []tvbox.Subscription{{ID: "one", Name: "local", URL: "https://local.example.com/list.json"}},
				ActiveSubID:   "one",
			}
			save := func() {
				t.Helper()
				if err := tvbox.NewStore(p.dir).SaveState(st); err != nil {
					t.Fatal(err)
				}
			}
			save()
			cloud, err := encodeSyncFile(syncFile{Version: 1, State: tvbox.State{
				Subscriptions: []tvbox.Subscription{{ID: "two", Name: "cloud", URL: "https://cloud.example.com/list.json"}},
			}})
			if err != nil {
				t.Fatal(err)
			}
			dav.client.Transport = updateRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Method == "GET" {
					r := updateResponse(200, string(cloud))
					r.Header.Set("ETag", `"v1"`)
					return r, nil
				}
				if req.Header.Get("If-Match") != `"v1"` {
					t.Fatal("lost version from preview")
				}
				if mode == "remote-conflict" {
					return updateResponse(412, ""), nil
				}
				if mode == "local-change" {
					st.Subscriptions[0].Name = "changed"
					save()
				}
				cloud, err = io.ReadAll(req.Body)
				return updateResponse(204, ""), err
			})
			ctx := t.Context()
			raw, version, err := dav.get(ctx)
			if err != nil {
				t.Fatal(err)
			}
			d := syncDraft{remote: &dav, raw: raw, version: version}
			d.summary, err = syncPreview(raw)
			if err != nil {
				t.Fatal(err)
			}
			got, err := d.upload(ctx, p, w, true)
			local := tvbox.NewStore(p.dir).LoadState()
			if mode == "merge" {
				if err != nil || len(got.Subscriptions) != 2 || len(local.Subscriptions) != 2 || got.ActiveSubID != "one" {
					t.Fatal("merge failed", got, local, err)
				}
			} else if err == nil || len(local.Subscriptions) != 1 || local.Subscriptions[0].Name != st.Subscriptions[0].Name {
				t.Fatal("local state overwritten", local, err)
			}
			remote, err := decodeSyncFile(cloud)
			if err != nil || (len(remote.State.Subscriptions) == 2) != (mode != "remote-conflict") {
				t.Fatal("cloud state mismatch", remote, err)
			}
		})
	}
}

func TestSyncPanelExport(t *testing.T) {
	dir := t.TempDir()
	var source string
	msg, err := saveSyncFile(t.Context(), dir, []byte("backup"), func(path, name string) (string, error) {
		source = path
		data, err := os.ReadFile(path)
		if err != nil || string(data) != "backup" || name != "gotube-tvbox.json" {
			t.Fatal("unexpected export", err)
		}
		return "", nil
	})
	if _, statErr := os.Stat(source); !os.IsNotExist(statErr) || err != nil || !strings.Contains(msg, "取消") {
		t.Fatal("cancelled export", err, statErr)
	}
}

func TestSyncPanel(t *testing.T) {
	m := &vodManager{task: mobileTask{ctx: t.Context(), busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	tt := newTestUI(t, func() {
		ui.Column().Children(m.syncPanel)
	}, 390, 1500)
	defer tt.Close()
	if err := tt.Click("完整备份与 WebDAV 同步"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	for _, label := range []string{"导出完整备份", "选择完整备份文件", "用已存连接预览", "连接并预览云端"} {
		if !tt.HasText(label) {
			t.Fatalf("missing %q from %v", label, tt.Texts())
		}
	}
}

func TestSyncPanelCloudPreview(t *testing.T) {
	for _, tc := range []struct {
		label   string
		version syncDAVVersion
	}{
		{"上传首份备份", syncDAVVersion{}},
		{"双向合并同步", syncDAVVersion{true, `"version"`}},
		{"服务器未返回强 ETag，仅可从云端恢复。", syncDAVVersion{true, ""}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dav := testSyncDAV(t)
			m := &vodManager{task: mobileTask{ctx: t.Context(), busy: ui.NewSignal(false), status: ui.NewSignal("")}}
			draft := &syncDraft{remote: &dav, version: tc.version}
			tt := newTestUI(t, func() {
				ui.Column().Children(func() {
					m.syncUploadPanel(draft, func() {})
					if tc.version.exists {
						m.syncRestorePanel(draft, func() {})
					}
				})
			}, 390, 1500)
			defer tt.Close()
			if !tt.HasText(tc.label) || tt.HasText("恢复所选内容") != tc.version.exists ||
				tt.HasText("覆盖云端备份") != (tc.version.exists && tc.version.writable()) ||
				strings.Contains(strings.Join(tt.Texts(), " "), dav.config.Password) {
				t.Fatal(tt.Texts())
			}
		})
	}
}
