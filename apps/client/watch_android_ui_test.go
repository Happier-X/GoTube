package main

import (
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestAndroidPickerPreservesExtras(t *testing.T) {
	d := &searchResult{Episodes: []string{"preview", "two", "one"}, EpisodeTitles: []string{"第2集预告", "第2集", "第1集"}}
	v := newEpisodeView(d, 2)
	selected := -1
	tt := newTestUI(t, func() {
		ui.Column().Style(pageStyle).Children(func() {
			for i := range d.Episodes {
				v.episodeCell(d, i, 2, map[int]string{0: "误配标题", 1: "重逢"}, true, func(n int) { selected = n })
			}
		})
	}, 390, 844)
	defer tt.Close()
	for _, label := range []string{"第2集预告", "重逢", "第1集"} {
		if !tt.HasText(label) {
			t.Errorf("missing %q", label)
		}
	}
	if tt.HasText("误配标题") {
		t.Error("metadata hid preview")
	}
	if err := tt.Click("第2集预告"); err != nil || selected != 0 {
		t.Errorf("manual preview: %d %v", selected, err)
	}
}

func TestAndroidWatchEpisodePresentation(t *testing.T) {
	for _, detail := range []searchResult{
		{},
		{Source: "directplay", Episodes: []string{"url"}},
		{Source: "movie", Episodes: []string{"url"}},
	} {
		if label := androidWatchEpisode(&detail, 0); label != "" {
			t.Fatalf("single item label = %q", label)
		}
	}
	drama := searchResult{Episodes: []string{"a", "b"}, EpisodeTitles: []string{"开篇", "终篇"}}
	if label := androidWatchEpisode(&drama, 1); label != "终篇" {
		t.Fatalf("short drama label = %q", label)
	}
}

func TestAndroidSeekByClampsAndUsesDisplayedPosition(t *testing.T) {
	for _, tc := range []struct {
		progress float64
		jump     int64
		want     time.Duration
	}{
		{0.1, -15, 0}, {0.9, 15, 100 * time.Second}, {0.25, 10, 35 * time.Second},
	} {
		if got := androidSeekBy(tc.progress, 100*time.Second, tc.jump); got != tc.want {
			t.Errorf("seek %+v = %v", tc, got)
		}
	}
}
