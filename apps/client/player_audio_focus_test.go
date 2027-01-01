//go:build !windows

package main

import (
	"reflect"
	"testing"

	"github.com/egoist/mygo"
)

func TestBoxAudioFocusEvents(t *testing.T) {
	box := &boxPlayer{PluginView: &mygo.PluginView{ID: 7}}
	player := &platformPlayer{box}
	var events [][2]bool
	player.watchAudioFocus(func(held, stopped bool) {
		events = append(events, [2]bool{held, stopped})
	})
	var playing []bool
	box.OnState(func(s platformVideoState) { playing = append(playing, s.Playing) })
	for _, msg := range []string{
		`{"id":8,"audioEpoch":1}`, // unrelated preload
		`{"id":7,"ready":true}`,
		`{"id":7,"focusHeldBack":true}`,
		`{"id":7,"focusHeldBack":true}`,
		`{"id":7,"playing":true}`,                // transient gain
		`{"id":7,"audioEpoch":1}`,                // unplug or permanent loss
		`{"id":7,"playing":true,"audioEpoch":0}`, // stale
		`{"id":7,"audioEpoch":1}`,
		`{"id":7,"audioEpoch":1,"playing":true}`, // explicit replay
	} {
		box.receive([]byte(msg))
	}
	if !reflect.DeepEqual(events, [][2]bool{{true, false}, {false, false}, {false, true}}) {
		t.Fatalf("focus changes %v", events)
	}
	if !reflect.DeepEqual(playing, []bool{false, false, false, true, false, false, true}) {
		t.Fatalf("playback changes %v", playing)
	}
}
