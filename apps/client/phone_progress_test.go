package main

import "testing"

func TestHistoryRemovalBySource(t *testing.T) {
	store := &deviceStore{dir: t.TempDir()}
	h := newEpisodeHistory(store, "site", "alice")
	d := searchResult{Source: "a", ID: "1", Title: "同名", Year: "2025", Episodes: make([]string, 4)}
	key := progressIdentity(&d)
	h.checkpoint(&d, 0, 17)
	h.checkpoint(&d, 1, 31)
	d.Source = "b"
	h.checkpoint(&d, 2, 51)
	short := searchResult{Source: shortDramaSource, ID: "dongpian:abc", short: true, Episodes: make([]string, 2)}
	if err := h.checkpoint(&short, 0, 14)(); err != nil {
		t.Fatal(err)
	}
	removal := h.prepareRemoval([]string{"a+1", "short-drama+dongpian:abc"})
	if h.position(key, 0) != 17 || newEpisodeHistory(store, "site", "alice").position(key, 1) != 31 {
		t.Fatal("progress removed before confirmation")
	}
	d.Source = "a"
	h.checkpoint(&d, 1, 31) // replayed while the request was in flight, even at the same second
	if err := removal.commit()(); err != nil {
		t.Fatal(err)
	}
	restored := newEpisodeHistory(store, "site", "alice")
	for _, history := range []*episodeHistory{h, restored} {
		if history.position(key, 0) != 0 || history.position(key, 1) != 31 || history.position(key, 2) != 51 || history.position(progressIdentity(&short), 0) != 0 {
			t.Fatal(history.shows)
		}
	}
	if restored.prepareRemoval(nil).commit() != nil {
		t.Fatal("empty selection wrote history")
	}
	if err := restored.prepareRemoval([]string{"b+1"}).commit()(); err != nil {
		t.Fatal(err)
	}
	if restored.position(key, 1) != 31 || restored.position(key, 2) != 0 {
		t.Fatal(restored.shows)
	}
}

func TestProgressClockLocalAndCloud(t *testing.T) {
	var clock progressClock
	v := videoState{Ready: true, DurationMS: 7200000}
	local, cloud := 0, 0
	for sec := 1; sec <= 3600; sec++ {
		v.PositionMS = int64(sec) * 1000
		save, upload := clock.due(v)
		if save {
			local++
		}
		if upload {
			cloud++
		}
	}
	if local != 720 || cloud != 120 {
		t.Fatal(local, cloud)
	}
	v.Checkpoint = true
	if save, upload := clock.due(v); !save || !upload {
		t.Fatal("exit did not flush unsent local progress")
	}
	if save, upload := clock.due(v); save || upload {
		t.Fatal("duplicate exit write")
	}
	v.PositionMS = 12000
	if _, upload := clock.due(v); !upload {
		t.Fatal("seek")
	}
	v.PositionMS = 0
	if _, upload := clock.due(v); !upload {
		t.Fatal("restart")
	}
	v.Ended = true
	v.DurationMS = 4200
	v.PositionMS = v.DurationMS
	if _, upload := clock.due(v); !upload {
		t.Fatal("very short episode")
	}
	v.Live = true
	v.PositionMS = 7200000
	if save, upload := clock.due(v); save || upload {
		t.Fatal("live")
	}
}
