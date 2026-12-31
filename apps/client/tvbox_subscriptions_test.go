package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestSavedLiveSubscription(t *testing.T) {
	device := &deviceStore{dir: t.TempDir()}
	dir := liveProfileDir(device, "https://site.example", "alice")
	sub := tvbox.Subscription{Name: "电视", URL: "https://list.example/index", UserAgent: " Player/1 "}
	p, err := savedLivePage(&tvbox.State{}, sub)
	if err != nil {
		t.Fatal(err)
	}
	client := newCMSHTTP()
	client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		ua := "Player/1"
		var body string
		switch r.URL.Path {
		case "/index":
			body = `{"urls":[{"url":"./one"},{"url":"./two"}]}`
		case "/one":
			body = "一台,https://cdn.example/a"
		case "/two":
			body = `{"lives":[{"url":"./inherit"},{"url":"./override","ua":"Local"}]}`
		case "/inherit":
			body = "继承,https://cdn.example/b"
		case "/override":
			ua = "Local"
			body = "自定义,https://cdn.example/c"
		default:
			t.Fatal(r.URL)
		}
		if r.UserAgent() != ua {
			t.Fatal(r.URL, r.UserAgent())
		}
		resp := updateResponse(200, body)
		resp.Request = r
		return resp, nil
	})
	fetch := func(p *libraryPage) {
		t.Helper()
		if _, err := p.fetch(t.Context(), client, ""); err != nil {
			t.Fatal(err)
		}
	}
	fetch(&p)
	if p.groups[0].Channels[0].Headers["User-Agent"] != "Player/1" {
		t.Fatal(p.groups)
	}
	if _, err = p.rememberLive(dir); err != nil {
		t.Fatal(err)
	}
	p = p.reloadLive(p.depots[1].URL)
	fetch(&p)
	if _, err = p.rememberLive(dir); err != nil {
		t.Fatal(err)
	}
	st := tvbox.NewStore(dir).LoadState()
	if len(st.Subscriptions) != 1 || st.ActiveDepotURL != "https://list.example/two" || st.ActiveSubID != p.subscription.ID {
		t.Fatal(st)
	}
	for _, other := range []string{liveProfileDir(device, "https://site.example", "bob"), liveProfileDir(device, "https://other.example", "alice")} {
		if len(tvbox.NewStore(other).LoadState().Subscriptions) > 0 {
			t.Fatal("subscriptions crossed profiles")
		}
	}
	p, err = savedLivePage(&st, st.Subscriptions[0])
	if err != nil {
		t.Fatal(err)
	}
	fetch(&p)
	if p.switched || len(p.sources) != 2 {
		t.Fatal(p)
	}
	for i, want := range []string{"Player/1", "Local"} {
		p.selected = &p.sources[i]
		fetch(&p)
		if p.groups[0].Channels[0].Headers["User-Agent"] != want {
			t.Fatal(p.groups)
		}
	}
	sub.Name = "改名"
	sub.UserAgent = ""
	edited, err := savedLivePage(&st, sub)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := edited.rememberLive(dir)
	if err != nil || len(updated.Subscriptions) != 1 || edited.subscription.ID != p.subscription.ID || edited.subscription.UserAgent != "" || updated.Subscriptions[0].Name != "改名" {
		t.Fatal(updated, err)
	}
	if _, err := tvbox.NewStore(dir).RemoveSubscription(edited.subscription.ID); err != nil {
		t.Fatal(err)
	}
	if st := tvbox.NewStore(dir).LoadState(); len(st.Subscriptions) != 0 || st.ActiveDepotURL != "" || st.ActiveSubID != "" {
		t.Fatal(st)
	}
	for _, invalid := range []tvbox.Subscription{{URL: sub.URL, UserAgent: "test\r\nFoo: x"}, {URL: sub.URL + "?secret=x"}, {URL: "https://127.0.0.1/list"}} {
		if _, err := savedLivePage(&st, invalid); err == nil {
			t.Fatal(invalid)
		}
	}
}

func TestSavedLiveControls(t *testing.T) {
	sub := tvbox.Subscription{ID: "a", Name: "新闻", URL: "https://list.example/news", UserAgent: "Test"}
	st := tvbox.State{Subscriptions: []tvbox.Subscription{sub}, ActiveSubID: sub.ID, ActiveDepotURL: "https://list.example/ok"}
	shelf := liveShelf{state: ui.NewSignal(&st)}
	address := ui.NewSignal("")
	var chosen libraryPage
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			task := mobileTask{busy: ui.NewSignal(false), status: ui.NewSignal("")}
			shelf.controls(task, address, func(p libraryPage) { chosen = p })
		})
	}, 390, 844)
	defer tt.Close()
	if err := tt.Click("当前 · 新闻 · list.example"); err != nil || chosen.depotURL != st.ActiveDepotURL || chosen.subscription != sub {
		t.Fatal(err, chosen, tt.Texts())
	}
	if err := tt.Click("编辑"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(time.Second)
	if address.Peek() != sub.URL || tt.Click("保存并打开") != nil || chosen.subscription.ID != "" || chosen.subscription.UserAgent != "Test" {
		t.Fatal(chosen, tt.Texts())
	}
}
