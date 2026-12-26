package main

import (
	"github.com/egoist/mygo/ui"
	"testing"
)

func TestTVBoxShortDramaFollowsVisibleEpisodes(t *testing.T) {
	d := searchResult{Source: "migrated", ID: "abc", Title: "剧", short: true, Episodes: []string{"https://cdn.example/1.mp4", "https://cdn.example/2.mp4", "https://cdn.example/3.mp4"}}
	v := newEpisodeView(&d, 0)
	v.history, v.identity = newEpisodeHistory(nil, "site", "user"), progressIdentity(&d)
	b := episodeBuffer{target: -1, current: d, staged: ui.NewSignal[*preparedEpisode](nil)}
	b.retarget(0, v)
	if b.target != 1 {
		t.Fatal("next episode was skipped", b.target)
	}
	v.hidden.Set(map[int]bool{1: true})
	b.retarget(0, v)
	if b.target != 2 {
		t.Fatal("hidden episode not skipped")
	}
	v.history.checkpoint(&d, 2, 18)
	b.retarget(0, v)
	if b.target != -1 {
		t.Fatal("must preserve saved position")
	}
}
