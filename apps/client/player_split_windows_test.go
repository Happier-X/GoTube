package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestSplitAudioClock(t *testing.T) {
	var c splitClock
	start := time.Now()
	tick := func(ms, v, a int) (float64, bool) {
		return c.follow(start.Add(time.Duration(ms)*time.Millisecond), time.Duration(v)*time.Millisecond, time.Duration(a)*time.Millisecond, 1)
	}
	for _, s := range [][3]int{{0, 0, 0}, {100, 100, 100}, {200, 200, 200}} {
		if r, j := tick(s[0], s[1], s[2]); r != 1 || j {
			t.Fatal(r, j)
		}
	}
	for _, s := range [][3]int{{400, 200, 350}, {500, 250, 350}, {600, 350, 900}, {700, 650, 900}, {800, 200, 900}} {
		if r, j := tick(s[0], s[1], s[2]); r != 0 || j {
			t.Fatalf("expected hold at %v: %v %v", s, r, j)
		}
	}
	if r, j := tick(900, 865, 900); r <= 0 || j {
		t.Fatal(r, j)
	}
	if r, j := tick(1000, 965, 1065); r >= 1 || r < .92 || j {
		t.Fatal(r, j)
	}
	if r, j := tick(1100, 1065, 905); r <= 1 || r > 1.08 || j {
		t.Fatal(r, j)
	}
	if r, j := tick(1200, 3000, 1100); r != 1 || !j {
		t.Fatal(r, j)
	}
}

func TestSplitAudioHTTP(t *testing.T) {
	ff := os.Getenv("GOTUBE_TEST_FFMPEG")
	if ff == "" {
		t.Skip("set GOTUBE_TEST_FFMPEG for Windows audio playback")
	}
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), ff, "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000", "-t", "12", "-c:a", "aac", "-movflags", "+faststart", filepath.Join(dir, "audio.m4a"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	srv := httptest.NewServer(http.FileServer(http.Dir(dir)))
	defer srv.Close()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	a, err := openSplitAudio(srv.URL + "/audio.m4a")
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	a.command("muted", 1)
	a.command("volume", .25)
	a.command("play", 0)
	st := platformVideoState{Ready: true, Playing: true, Duration: 12 * time.Second}
	var b mediaBuffer
	poll := func() bool {
		t.Helper()
		ready, err := a.sync(st, b)
		if err != nil {
			t.Fatal(err)
		}
		return ready
	}
	wait := func() {
		t.Helper()
		for start := time.Now(); !poll(); time.Sleep(100 * time.Millisecond) {
			if time.Since(start) > 6*time.Second {
				t.Fatal("audio never ready")
			}
		}
	}
	wait()
	run := func(rate float64) {
		t.Helper()
		base := st.Position
		start := time.Now()
		for time.Since(start) < 1200*time.Millisecond {
			time.Sleep(100 * time.Millisecond)
			st.Position = base + time.Duration(float64(time.Since(start))*rate)
			poll()
		}
		pos := a.player.Position()
		t.Logf("rate %.2f video %v audio %v", rate, st.Position, pos)
		if (pos - st.Position).Abs() > 300*time.Millisecond {
			t.Fatal("audio drift")
		}
	}
	run(1)
	a.command("pause", 0)
	st.Playing = false
	poll()
	held := a.player.Position()
	time.Sleep(300 * time.Millisecond)
	if (a.player.Position() - held).Abs() > 80*time.Millisecond {
		t.Fatal("pause")
	}
	for _, target := range []int{6, 2} {
		a.command("seek", float64(target))
		st.Position = time.Duration(target) * time.Second
		if poll() || a.player.Playing() {
			t.Fatal("audio started during explicit seek")
		}
		wait()
		if (st.Position - a.player.Position()).Abs() > 100*time.Millisecond {
			t.Fatal("seek", a.player.Position())
		}
		a.command("rate", 1.5)
		a.command("play", 0)
		st.Playing = true
		poll()
		run(1.5)
		b.waiting = true
		poll()
		if a.player.Playing() {
			t.Fatal("audio during buffering")
		}
		b.waiting = false
	}
	a.close()
	bad, err := openSplitAudio(srv.URL + "/missing.m4a")
	if err != nil {
		return
	}
	defer bad.close()
	for start := time.Now(); time.Since(start) < 6*time.Second; time.Sleep(100 * time.Millisecond) {
		if _, err := bad.sync(st, b); err != nil {
			t.Log(err)
			return
		}
	}
	t.Fatal("missing audio did not fail")
}
