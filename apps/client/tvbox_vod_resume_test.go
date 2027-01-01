package main

import (
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func TestVODResumeAmbiguousLabels(t *testing.T) {
	d := watchFilm()
	c := vodCursor{d, 0, 1}
	before := c.checkpoint("")
	d.detail.Routes[0].Episodes = append(c.line().Episodes, tvbox.Episode{Name: "02", URL: "another"})
	repeated := c.checkpoint("")
	if got, ok := restoreVOD(d, repeated); !ok || got != c {
		t.Fatal("exact episode lost")
	}
	d.detail.Routes[0].Episodes[1].URL = "changed"
	if _, ok := restoreVOD(d, before); ok {
		t.Fatal("backup hid ambiguity in the original route")
	}
	d.detail.Routes = d.detail.Routes[1:]
	if _, ok := restoreVOD(d, repeated); ok {
		t.Fatal("guessed previously repeated episode after route removal")
	}
	if got, ok := restoreVOD(d, before); !ok || got.index != 1 {
		t.Fatal("unique label could not move to a new route")
	}
}

func TestVODResumeCompletion(t *testing.T) {
	d := watchFilm()
	c := vodCursor{d, 0, 1}
	for _, tc := range []struct {
		position, duration time.Duration
		finished           bool
		next               bool
	}{
		{58999 * time.Millisecond, time.Minute, false, false},
		{59 * time.Second, time.Minute, false, true},
		{61 * time.Second, time.Minute, false, true},
		{5 * time.Second, 0, false, false},
		{0, 0, true, true},
		{0, time.Second, false, false},
	} {
		h := c.checkpoint("")
		h.Position, h.Duration, h.Finished = tc.position, tc.duration, tc.finished
		target, at := c.continuation(h)
		if tc.next {
			if target.index != 2 || at != 0 {
				t.Fatal(tc, target, at)
			}
			if replay, start := target.continuation(h); replay != target || start != 0 {
				t.Fatal("final replay", tc)
			}
		} else if target != c || at != tc.position {
			t.Fatal(tc, target, at)
		}
	}
}

func TestVODResumeEndAndReplay(t *testing.T) {
	c := vodCursor{watchFilm(), 0, 1}
	store := tvbox.NewStore("")
	now := time.Now()
	h := c.checkpoint("高清")
	h.Position, h.Duration, h.UpdatedAt = 30*time.Second, time.Minute, now.Add(-time.Hour)
	if err := store.SaveHistory(h); err != nil {
		t.Fatal(err)
	}
	r := vodRecorder{store: store, entry: c.checkpoint("高清")}
	zero := videoState{Ready: true, Checkpoint: true}
	if r.record(zero, now) || store.History()[0].Position != h.Position {
		t.Fatal("early cleanup erased resume")
	}
	if !r.record(videoState{Ready: true, DurationMS: 60000, PositionMS: 31000}, now) {
		t.Fatal("first tick")
	}
	end := videoState{Ready: true, Ended: true, Checkpoint: true}
	if !r.record(end, now.Add(time.Second)) || r.record(end, now.Add(2*time.Second)) || r.record(zero, now.Add(3*time.Second)) {
		t.Fatal("completion not stable across cleanup")
	}
	got := store.History()[0]
	if !got.Finished || got.Position != time.Minute || got.Duration != time.Minute {
		t.Fatal(got)
	}
	if !r.record(videoState{Ready: true, PositionMS: 100, DurationMS: 60000}, now.Add(4*time.Second)) || store.History()[0].Finished {
		t.Fatal("replay suppressed by checkpoint interval")
	}
	if !r.record(zero, now.Add(5*time.Second)) || store.History()[0].Position != 0 {
		t.Fatal("explicit seek back to zero lost")
	}
}
