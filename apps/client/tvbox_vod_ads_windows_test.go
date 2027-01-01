package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestWindowsVODAdPreference(t *testing.T) {
	a := &app{store: &deviceStore{dir: t.TempDir()}}
	panel := func() { ui.Column().Children(a.playbackPreferences) }
	first := newTestUI(t, panel, 480, 2200)
	if first.Click("播放去广告 · 开") != nil {
		first.Close()
		t.Fatal("missing Windows HLS setting")
	}
	first.Advance(time.Millisecond * 50)
	first.Close()
	second := newTestUI(t, panel, 480, 2200)
	defer second.Close()
	if !second.HasText("播放去广告 · 关") || filterVODAds(&libraryPlayback{}, a.store.loadSettings()) || !second.HasText("下集预缓冲 · 关") {
		t.Fatal(second.Texts())
	}
}

func TestWindowsPreloadPreference(t *testing.T) {
	a := &app{store: &deviceStore{dir: t.TempDir()}}
	panel := func() { ui.Column().Children(a.playbackPreferences) }
	toggle := func(before, after string, want bool) {
		t.Helper()
		view := newTestUI(t, panel, 480, 2200)
		defer view.Close()
		if err := view.Click(before); err != nil {
			t.Fatal(err, view.Texts())
		}
		view.Advance(50 * time.Millisecond)
		if !view.HasText(after) || a.store.loadSettings().NextEpisodePreCache != want {
			t.Fatal(view.Texts())
		}
	}
	const off, on = "下集预缓冲 · 关", "下集预缓冲 · 非计费网络"
	toggle(off, on, true)
	toggle(on, off, false)
}

func TestWindowsVODAdRelay(t *testing.T) {
	const raw = "https://stream.example/list.m3u8?sig=x"
	v := &libraryPlayback{media: raw}
	if !needsVODHLSRelay(v, raw, settings{}) || needsVODHLSRelay(v, raw, settings{DisablePlaybackAdBlock: true}) || needsVODHLSRelay(v, "https://stream.example/file.mp4", settings{}) {
		t.Fatal("headerless route selection")
	}
	local := &http.Client{Timeout: 5 * time.Second}
	defer local.CloseIdleConnections()
	read := func(addr string) string {
		t.Helper()
		resp, err := local.Get(addr)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != 200 {
			t.Fatal(resp.Status, err)
		}
		return string(data)
	}
	for _, tc := range []struct {
		live, disabled, tracks bool
		want                   int
	}{{false, false, false, 2}, {false, true, false, 3}, {true, false, false, 3}, {false, false, true, 3}} {
		v.live = tc.live
		client := newCMSHTTP()
		client.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			body := "#EXTM3U\n#EXTINF:10,\na.ts\n#EXTINF:5,\nads/clip.ts\n#EXTINF:10,\nb.ts\n#EXT-X-ENDLIST\n"
			if r.URL.String() == raw {
				body = "#EXTM3U\n"
				if tc.tracks {
					body += "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"a\",URI=\"audio\"\n"
				}
				body += "#EXT-X-STREAM-INF:BANDWIDTH=10,AUDIO=\"a\"\nvariant\n"
			}
			resp := updateResponse(200, body)
			resp.Request = r
			return resp, nil
		})
		root, err := openPlaybackRelay(t.Context(), client, raw, nil, filterVODAds(v, settings{DisablePlaybackAdBlock: tc.disabled}))
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Fields(read(root))
		got := read(strings.TrimSuffix(root, "stream.m3u8") + lines[len(lines)-1])
		if strings.Count(got, "#EXTINF:") != tc.want || strings.Contains(got, ".ts") {
			t.Fatalf("%+v: %s", tc, got)
		}
	}
}
