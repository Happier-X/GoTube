package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestDASHFallbackManifest(t *testing.T) {
	const manifest = `<MPD type="dynamic"><Period><AdaptationSet><SegmentTemplate media="chunk-$Number$.m4s"/></AdaptationSet></Period></MPD>`
	var probes atomic.Int32
	client := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		probes.Add(1)
		resp := updateResponse(200, manifest)
		resp.Request = r
		return resp, nil
	})}
	root, err := openVODRelay(t.Context(), client, "https://cdn.example/movie.mpd", nil, false)
	if err != nil || probes.Load() != 0 {
		t.Fatal("synchronous manifest probe", err)
	}
	base := strings.TrimSuffix(root, "stream.mpd")
	local := &http.Client{Timeout: 5 * time.Second}
	for _, leaf := range []string{"video.mp4", "audio.m4a", "stream.mpd"} {
		resp, err := local.Get(base + leaf)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			t.Fatal(err)
		}
		if leaf == "stream.mpd" {
			if resp.StatusCode != 200 || !bytes.Contains(body, []byte("SegmentTemplate")) {
				t.Fatal(resp.Status, string(body))
			}
		} else if resp.StatusCode != 404 {
			t.Fatal(leaf, resp.Status)
		}
	}
	if probes.Load() != 2 {
		t.Fatal("expected one shared probe plus manifest fallback", probes.Load())
	}
}

func TestLiveHLSHandoff(t *testing.T) {
	m, _, _ := mfTestPlayer(t, ui.VideoReady)
	p := windowsPlayer(nil, "")
	p.native, p.live = m, true
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.cancel = cancel
	p.lastNative = platformVideoState{Ready: true, Position: time.Hour}
	p.Play()
	p.retireNative()
	if len(p.pending) != 1 || p.pending[0].Name != "play" {
		t.Fatal("live handoff must not seek", p.pending)
	}
}

func mfFixture(t *testing.T, kind string) string {
	t.Helper()
	ff := os.Getenv("GOTUBE_TEST_FFMPEG")
	if ff == "" {
		t.Skip("set GOTUBE_TEST_FFMPEG to exercise Media Foundation")
	}
	dir := t.TempDir()
	run := func(args ...string) {
		cmd := exec.CommandContext(t.Context(), ff, append([]string{"-v", "error"}, args...)...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	run("-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "12", "-c:v", "libopenh264", "-g", "25", "-c:a", "aac", "-movflags", "+faststart", "movie.mp4")
	name := "movie.m3u8"
	if kind == "dash" {
		name = "movie.mpd"
		run("-i", "movie.mp4", "-an", "-c", "copy", "-movflags", "+faststart", "video.mp4")
		run("-i", "movie.mp4", "-vn", "-c", "copy", "-movflags", "+faststart", "sound.m4a")
		body := `<MPD type="static" mediaPresentationDuration="PT12S"><Period><AdaptationSet mimeType="video/mp4"><Representation id="1" codecs="avc1.42c01e" bandwidth="300000"><BaseURL>video.mp4</BaseURL></Representation></AdaptationSet><AdaptationSet mimeType="audio/mp4"><Representation id="2" codecs="mp4a.40.2" bandwidth="96000"><BaseURL>sound.m4a</BaseURL></Representation></AdaptationSet></Period></MPD>`
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	} else {
		args := []string{"-i", "movie.mp4", "-c", "copy", "-f", "hls", "-hls_time", "2", "-hls_list_size", "0"}
		if kind == "live" {
			args = append(args, "-hls_flags", "omit_endlist")
		}
		run(append(args, name)...)
	}
	client := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		leaf := strings.TrimPrefix(r.URL.Path, "/")
		if r.URL.Host != "cdn.example" || !filepath.IsLocal(leaf) || r.Header.Get("Referer") != "https://site.example/" {
			t.Errorf("bad request %s", r.URL)
			return nil, errCMS
		}
		data, err := os.ReadFile(filepath.Join(dir, leaf))
		if err != nil {
			return nil, err
		}
		w := httptest.NewRecorder()
		if strings.HasSuffix(leaf, ".m3u8") {
			w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
		}
		if strings.HasSuffix(leaf, ".ts") {
			w.Header().Set("Content-Type", "video/mp2t")
		}
		http.ServeContent(w, r, leaf, time.Time{}, bytes.NewReader(data))
		resp := w.Result()
		resp.Request = r
		return resp, nil
	})}
	open := openVODRelay
	if kind == "live" {
		open = openPlaybackRelay
	}
	src, err := open(t.Context(), client, "https://cdn.example/"+name, map[string]string{"Referer": "https://site.example/"}, false)
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestNativeHLS(t *testing.T) {
	testAdaptive(t, "hls")
}

func TestNativeLiveHLS(t *testing.T) {
	testAdaptive(t, "live")
}

func TestNativeSplitDASH(t *testing.T) {
	testAdaptive(t, "dash")
}

func testAdaptive(t *testing.T, kind string) {
	t.Helper()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	src := mfFixture(t, kind)
	p := nativeForeground(nil, src, kind == "live")
	if p == nil {
		t.Fatal("native route rejected")
	}
	defer p.Destroy()
	if (p.split != nil) != (kind == "dash") {
		t.Fatal("incorrect audio path")
	}
	p.command("volume", 0)
	tt := ui.NewTester(func() { ui.Video(p.native.player).Style(s.Width(160), s.Height(96)) }, 160, 96)
	defer tt.Close()
	var st platformVideoState
	step := 0
	var last time.Time
	for start := time.Now(); time.Since(start) < 14*time.Second; time.Sleep(20 * time.Millisecond) {
		tt.Frame()
		if time.Since(last) < 100*time.Millisecond {
			continue
		}
		last = time.Now()
		st, _ = p.nativeState()
		if st.Error != "" {
			t.Fatalf("phase %d: %v", step, st.Error)
		}
		if st.Ready {
			p.lastNative = st
		}
		if p.split != nil && (step == 1 && st.Position >= time.Second || step == 3 && st.Position >= 8*time.Second || step == 4 && st.Position >= 4*time.Second && st.Position < 6*time.Second) && st.Playing {
			d := st.Position - p.split.player.Position()
			t.Logf("phase %d audio skew %v", step, d)
			if d.Abs() > 300*time.Millisecond {
				t.Fatal("audio drift")
			}
		}
		switch step {
		case 0:
			if !st.Ready {
				continue
			}
			p.Play()
		case 1:
			if !st.Playing || st.Position < time.Second {
				continue
			}
			p.Pause()
		case 2:
			if st.Playing || p.split != nil && p.split.player.Playing() {
				t.Fatal("pause failed")
			}
			if kind == "live" {
				return
			}
			p.Seek(6 * time.Second)
			p.SetRate(1.5)
			p.Play()
		case 3:
			if !st.Playing || st.Position < 8*time.Second {
				continue
			}
			p.Seek(2 * time.Second)
			p.SetRate(1)
		case 4:
			if !st.Playing || st.Position < 4*time.Second || st.Position > 6*time.Second {
				continue
			}
		}
		if step == 4 {
			return
		}
		step++
	}
	t.Fatal(step, st)
}
