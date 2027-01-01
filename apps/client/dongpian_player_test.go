package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

func TestDPOptionsIndependent(t *testing.T) {
	m := vodManager{task: mobileTask{busy: ui.NewSignal(false)}}
	d := &tvbox.VodDetail{}
	stream := &dpStream{Selected: "q1", Route: "1080P-官方S"}
	for _, flag := range []string{"智能优选", "1080P-官方V", "1080P-官方S", "专享4K-Y", "海外-官方C", "备用直连"} {
		d.Routes = append(d.Routes, tvbox.PlayRoute{Flag: flag, Episodes: []tvbox.Episode{{URL: "ep4", Index: 3}}})
		stream.Routes = append(stream.Routes, flag)
	}
	for i := 1; i <= 34; i++ {
		stream.Qualities = append(stream.Qualities, streamQuality{Name: fmt.Sprintf("资源%d", i), URL: fmt.Sprintf("q%d", i)})
	}
	p := &dpPlayback{choice: dpChoice{route: 2, quality: "q1"}, stream: stream}
	for _, width := range []float32{390, 840, 1280} {
		var got dpChoice
		tt := newTestUI(t, func() {
			ui.Column().Style(pageStyle).Children(func() {
				m.dpOptions(d, p, func(q dpChoice, automatic bool) {
					if automatic {
						t.Error("manual selection marked automatic")
					}
					got = q
				})
			})
		}, width, 1600)
		if err := tt.Click("资源34"); err != nil || got != (dpChoice{route: 2, quality: "q34"}) {
			t.Fatal(width, got, err)
		}
		if err := tt.Click("备用直连"); err != nil || got != (dpChoice{route: 5}) {
			t.Fatal(width, got, err)
		}
		if err := tt.Click("智能优选"); err != nil || got != (dpChoice{}) {
			t.Fatal(width, got, err)
		}
		tt.Close()
	}
}

func TestDPPlayerRouteSwitchMatchesEpisodeAndClearsQuality(t *testing.T) {
	first, fourth := tvbox.Episode{URL: "a", Index: 0}, tvbox.Episode{URL: "d", Index: 3}
	d := &tvbox.VodDetail{Routes: []tvbox.PlayRoute{
		{Flag: "智能优选", Episodes: []tvbox.Episode{first, fourth}},
		{Flag: "官方", Episodes: []tvbox.Episode{fourth, first}},
		{Flag: "无同集", Episodes: []tvbox.Episode{first}},
		{Flag: "重复", Episodes: []tvbox.Episode{fourth, fourth}},
	}}
	q := dpChoice{route: 0, index: 1, quality: "manual"}
	if got, ok := q.onRoute(d, 1); !ok || got != (dpChoice{route: 1, index: 0}) {
		t.Fatalf("route switch = %+v, %v", got, ok)
	}
	for _, route := range []int{-1, 2, 3, 4} {
		if _, ok := q.onRoute(d, route); ok {
			t.Errorf("matched invalid or ambiguous route %d", route)
		}
	}
}

func TestDPPlayerRecoveryWrapsOncePerFailurePoint(t *testing.T) {
	stream := &dpStream{Selected: "32"}
	for i := 0; i < 34; i++ {
		stream.Qualities = append(stream.Qualities, streamQuality{Name: "同名资源", URL: fmt.Sprint(i)})
	}
	p := dpPlayback{choice: dpChoice{route: 2, index: 3}, stream: stream}
	for i := 0; i < 33; i++ {
		got, ok := p.alternate(10 * time.Minute)
		if !ok || got != (dpChoice{route: 2, index: 3, quality: fmt.Sprint((33 + i) % 34)}) {
			t.Fatalf("candidate %d = %+v, %v", i, got, ok)
		}
		// The plugin may keep opening the same provider despite each request.
	}
	if _, ok := p.alternate(10*time.Minute + 30*time.Second); ok {
		t.Fatal("retried an exhausted line")
	}
	if got, ok := p.alternate(9 * time.Minute); !ok || got.quality != "33" {
		t.Fatalf("did not reset after seek: %+v, %v", got, ok)
	}
}

func TestDPPlayerRecoverySkipsActualProvider(t *testing.T) {
	p := dpPlayback{stream: &dpStream{Qualities: []streamQuality{{URL: "A"}, {URL: "B"}, {URL: "C"}}, Selected: "A"}}
	if got, ok := p.alternate(0); !ok || got.quality != "B" {
		t.Fatalf("candidate = %+v, %v", got, ok)
	}
	p.stream.Selected = "C"
	if _, ok := p.alternate(time.Second); ok {
		t.Fatal("retried an already selected or requested provider")
	}
}
