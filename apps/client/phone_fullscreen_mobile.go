//go:build !windows

package main

func (a *app) trackFullscreenVideo() func(platformVideoState) {
	p := a.pip
	if p == nil {
		return func(platformVideoState) {}
	}
	p.decoder++
	id := p.decoder
	p.shape = 0
	return func(state platformVideoState) {
		if a.pip != p || p.decoder != id || state.Error != "" {
			return
		}
		shape := phoneVideoShape(state.Width, state.Height)
		if shape == 0 || shape == p.shape {
			return
		}
		p.shape = shape
		if a.fullscreen.Peek() && !a.inPip() {
			a.syncPhoneFullscreen(true)
		}
	}
}
