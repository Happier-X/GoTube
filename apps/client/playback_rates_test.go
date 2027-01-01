package main

import (
	"fmt"
	"testing"
)

func TestPlaybackRatePreferences(t *testing.T) {
	for _, android := range []bool{false, true} {
		a := &app{store: &deviceStore{dir: t.TempDir()}}
		tt := newTestUI(t, func() { a.playbackOptions(android) }, 390, 2200)
		order := playbackRateOrder(android)
		index := 0
		for range order {
			label := fmt.Sprintf("默认倍速 · %g×", playbackRates[index])
			if err := tt.Click(label); err != nil {
				t.Fatal(label, err)
			}
			index = order.next(index)
			if got := a.store.loadSettings().PlaybackSpeed; got != index {
				t.Fatalf("android=%t after %s: saved %d, want %d", android, label, got, index)
			}
		}
		tt.Close()
	}
}

func TestPlaybackRateOrder(t *testing.T) {
	for _, tc := range []struct {
		name    string
		android bool
		want    []float64
	}{
		{"Windows TVBox", false, []float64{0.5, 0.75, 1, 1.25, 1.5, 2}},
		{"Android phone and tablet", true, []float64{0.5, 0.75, 1, 1.25, 1.5, 2, 2.5, 3}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			order := playbackRateOrder(tc.android)
			if len(order) != len(tc.want) {
				t.Fatalf("order = %v, want %d rates", order, len(tc.want))
			}
			for i, index := range order {
				if playbackRates[index] != tc.want[i] || order.savedIndex(index) != index {
					t.Errorf("option %d: index %d, want %g×", i, index, tc.want[i])
				}
				if order.next(index) != order[(i+1)%len(order)] {
					t.Errorf("wrong successor for %g×", tc.want[i])
				}
			}
			for index, want := range []float64{1, 1.25, 1.5, 2, 0.75} {
				if got := playbackRates[order.savedIndex(index)]; got != want {
					t.Errorf("legacy index %d: got %g×, want %g×", index, got, want)
				}
			}
			for _, index := range []int{-1, len(tc.want), len(tc.want) + 1} {
				if order.savedIndex(index) != 0 {
					t.Errorf("unsupported index %d should default to 1×", index)
				}
			}
		})
	}
}
