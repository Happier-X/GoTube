//go:build !windows

package main

import (
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/videoplayer"
	"github.com/egoist/mygo/ui"
)

type platformVideoState = videoplayer.State

type platformPlayer struct{ *videoplayer.Player }

func (p *platformPlayer) setCaption(string) {}

// Android uses the MediaPlayer track picker in mobile_audio.go.
func (p *platformPlayer) audioTools() {}

func configurePlatform() {}

func platformMediaURLProblem(source, site string) string { return mediaURLProblem(source, site) }

func newPlatformPlayer(win *mygo.Window, source string) (*platformPlayer, error) {
	player, err := videoplayer.New(win, source, videoplayer.Options{})
	if err != nil {
		return nil, err
	}
	return &platformPlayer{player}, nil
}

func (p *platformPlayer) view() ui.NativeWebView { return p.Player }
