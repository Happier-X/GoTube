package main

import (
	"encoding/json"
	"net/http"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/lounge"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestLoungeScope(t *testing.T) {
	p := testVOD(t, func(*http.Request) string { return vodDoc })
	s := tvbox.NewStore(p.dir)
	_, st, err := s.AddSubscriptionWithUA("Demo", "https://lists.example/public", "secret")
	if err != nil {
		t.Fatal(err)
	}
	cat, err := p.loungeCatalog(t.Context(), tvbox.NewStore(""))
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Sources) != 2 || len(cat.Subscriptions()) != 1 || !cat.Current() {
		t.Fatal(cat.Sources)
	}
	raw, err := json.Marshal([]any{cat.Sources, cat.Subscriptions()})
	if err != nil || strings.Contains(string(raw), "secret") || strings.Contains(string(raw), "cms.example") {
		t.Fatal(err, string(raw))
	}
	st.ActiveDepotURL = "https://lists.example/next"
	if err = s.SaveState(st); err != nil {
		t.Fatal(err)
	}
	if cat.Current() {
		t.Fatal("old depot still accessible")
	}
}

func TestLoungePanel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows host")
	}
	a := &app{}
	srv, err := lounge.Start(t.TempDir(), "127.0.0.1:0", &lounge.Catalog{Watch: tvbox.NewStore("")})
	if err != nil {
		t.Fatal(err)
	}
	a.lounge.server = srv
	defer a.lounge.stop()
	m := &vodManager{task: mobileTask{a: a, busy: ui.NewSignal(false), status: ui.NewSignal("")}}
	tt := newTestUI(t, func() { ui.Column().Children(m.loungePanel) }, 760, 900)
	defer tt.Close()
	for _, button := range []string{"客厅伴侣 · Android TV", "生成新配对码", "停止客厅伴侣"} {
		if err := tt.Click(button); err != nil {
			t.Fatal(err, tt.Texts())
		}
		tt.Advance(time.Second)
		if button == "生成新配对码" && (len(srv.Code()) != 8 || !tt.HasText(srv.DisplayFingerprint())) {
			t.Fatal(tt.Texts())
		}
	}
	if a.lounge.server != nil || !tt.HasText("开启客厅伴侣") {
		t.Fatal(tt.Texts())
	}
}

func TestSyncSearchOldProgress(t *testing.T) {
	p, w, f := newSyncTestProfile(t, "first")
	h := (vodCursor{film: f}).checkpoint("")
	h.SiteKey = f.hit.source.previousWatchKey("first")
	if err := w.SaveHistory(h); err != nil {
		t.Fatal(err)
	}
	if f.hit.source.savedKey(w, h.VodID) != h.SiteKey {
		t.Fatal("old history key not matched")
	}
	p2, w2, f2 := newSyncTestProfile(t, "second")
	if _, err := syncRestore(p2, w2, syncRaw(t, p, w), syncAll); err != nil {
		t.Fatal(err)
	}
	if f2.hit.source.savedKey(w2, h.VodID) != "first."+h.SiteKey {
		t.Fatal("old key lost after sync")
	}
	f2.hit.source.page.site.API = "https://changed.example"
	if f2.hit.source.savedKey(w2, h.VodID) != f2.hit.source.watchKey() {
		t.Fatal("matched another source")
	}
}
