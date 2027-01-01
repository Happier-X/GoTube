package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestMFRoute(t *testing.T) {
	url, _ := fixtureVODRelay(t, "movie.M4V", []byte("data"))
	if !mfSource(url) {
		t.Fatal("MP4 loopback route not recognized")
	}
	for _, src := range []string{"https://cdn.example/movie.mp4", url + "?x=1", url + "/more", "http://127.0.0.1:80/stream.mp4", "http://127.0.0.1:80/gotube-live/key/stream.m3u8", "http://localhost:8080/gotube-live/key/stream.mp4"} {
		if mfSource(src) {
			t.Errorf("unexpected native source %s", src)
		}
	}
}

func TestMFHandoff(t *testing.T) {
	m, engine, _ := mfTestPlayer(t, ui.VideoReady)
	p := windowsPlayer(nil, "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p.native, p.cancel = m, cancel
	p.lastNative = platformVideoState{Ready: true, Position: 12 * time.Second}
	p.command("volume", .25)
	p.SetRate(1.5)
	p.Play()
	p.Seek(15 * time.Second)
	p.Pause()
	p.retireNative()
	if ctx.Err() == nil || engine.closes != 1 || p.native != nil || p.cancel != nil {
		t.Fatal("native engine still active")
	}
	want := map[string]float64{"volume": .25, "rate": 1.5, "pause": 0, "seek": 15}
	for _, cmd := range p.pending {
		if v, ok := want[cmd.Name]; !ok || v != cmd.Value {
			t.Fatal(p.pending)
		}
		delete(want, cmd.Name)
	}
	if len(want) > 0 {
		t.Fatal(want)
	}
}

// Exercise the actual Windows media clock, renderer and byte-range relay.
func TestMFLoopbackPlayback(t *testing.T) {
	ff := os.Getenv("GOTUBE_TEST_FFMPEG")
	if ff == "" {
		t.Skip("set GOTUBE_TEST_FFMPEG for the Windows MF smoke test")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	file := filepath.Join(t.TempDir(), "video.mp4")
	cmd := exec.CommandContext(t.Context(), ff, "-v", "error", "-f", "lavfi", "-i", "testsrc2=size=160x96:rate=25", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-t", "8", "-c:v", "libopenh264", "-g", "25", "-c:a", "aac", "-movflags", "+faststart", file)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	src, calls := fixtureVODRelay(t, "movie.mp4", data)
	m, err := openMFPlayer(src)
	if err != nil {
		t.Fatal(err)
	}
	defer m.close()
	p := windowsPlayer(nil, src)
	p.native = m
	p.nativeView = ui.NewSignal(true)
	p.command("volume", 0)
	state := ui.NewSignal(platformVideoState{})
	tt := ui.NewTester(func() { p.surface(s.Of(s.Width(160), s.Height(96)), libraryChrome("movie"), state) }, 160, 96)
	defer tt.Close()
	wait := func(name string, match func(platformVideoState) bool) {
		t.Helper()
		var st platformVideoState
		for start := time.Now(); time.Since(start) < 7*time.Second; time.Sleep(20 * time.Millisecond) {
			tt.Frame()
			st, _ = m.snapshot()
			if st.Error != "" {
				break
			}
			if match(st) {
				return
			}
		}
		t.Fatalf("%s calls=%d state=%+v", name, calls.Load(), st)
	}
	wait("metadata", func(st platformVideoState) bool { return st.Ready && st.Duration > 7*time.Second })
	p.Play()
	wait("playing", func(st platformVideoState) bool { return st.Playing && st.Position > 200*time.Millisecond })
	if st, b := m.snapshot(); b.end <= st.Position {
		t.Fatalf("no buffered range at %v: %+v", st.Position, b)
	}
	p.Pause()
	p.Seek(5 * time.Second)
	p.Seek(2 * time.Second)
	p.SetRate(1.5)
	p.Play()
	wait("seek", func(st platformVideoState) bool {
		return st.Playing && st.Position > 2400*time.Millisecond && st.Position < 4*time.Second
	})
	p.Pause()
	wait("paused", func(st platformVideoState) bool { return !st.Playing && !st.Ended })
}
