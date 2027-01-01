package main

import (
	"errors"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

const (
	// Leave WebView2 time to load before the shared nine-second VOD watchdog.
	mfStartupTimeout = 5 * time.Second
	mfSeekGuard      = 1500 * time.Millisecond
)

// Main thread only. Mount player in ui.Video and poll snapshot even while
// paused. MyGo drives the engine only after attachment, and detach alone
// does not stop an audible player.
type mfPlayer struct {
	player   *ui.VideoPlayer
	opened   time.Time
	failure  string
	playing  bool
	rate     float64
	prepared bool
	seek     *mfSeek
}

type mfSeek struct {
	target  time.Duration
	shown   time.Duration
	sent    time.Time
	retried bool
}

func openMFPlayer(source string) (*mfPlayer, error) {
	source = strings.TrimSpace(source)
	if source == "" || strings.ContainsRune(source, 0) {
		return nil, errors.New("Media Foundation: invalid source")
	}
	v, err := video.OpenURL(source)
	if err != nil {
		return nil, err
	}
	// Let the owner restore position and audio settings before playback.
	v.Pause()
	return &mfPlayer{player: v, opened: time.Now(), rate: 1}, nil
}

func (p *mfPlayer) command(name string, value float64) {
	if p == nil || p.player == nil || p.failure != "" || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	v := p.player
	switch name {
	case "play":
		p.playing = true
		// Play on an ended MyGo player implicitly seeks to zero.
		if v.Ended() && p.seek != nil {
			p.sendSeek(time.Now())
		}
		v.Play()
		if p.rate != 1 {
			v.SetRate(p.rate)
		}
	case "pause":
		p.playing = false
		v.Pause()
	case "seek":
		if value >= float64(math.MaxInt64)/float64(time.Second) {
			return
		}
		p.seek = &mfSeek{target: time.Duration(max(value, 0) * float64(time.Second))}
		if v.Ready() {
			p.sendSeek(time.Now())
		}
	case "rate":
		if value > 0 {
			p.rate = value
			v.SetRate(value)
		}
	case "volume":
		v.SetVolume(min(max(value, 0), 1))
	case "muted":
		v.SetMuted(value != 0)
	}
}

func (p *mfPlayer) sendSeek(now time.Time) {
	if d := p.player.Duration(); d > 0 {
		p.seek.target = min(p.seek.target, d)
	}
	p.seek.sent = now
	p.seek.shown = p.seek.target
	p.player.Seek(p.seek.target)
}

func (p *mfPlayer) snapshot() (platformVideoState, mediaBuffer) {
	if p == nil || p.player == nil {
		return platformVideoState{}, mediaBuffer{}
	}
	v := p.player
	now := time.Now()
	ready := v.Ready()
	if p.failure == "" {
		switch {
		case v.Err() != nil:
			p.failure = v.Err().Error()
		case !ready && v.Ended():
			p.failure = "decode-error"
		case !ready && now.Sub(p.opened) >= mfStartupTimeout:
			p.failure = "Media Foundation: timed out waiting for the first frame"
		}
		if p.failure != "" {
			v.Pause()
		}
	}
	if p.failure != "" {
		return platformVideoState{Error: p.failure}, mediaBuffer{}
	}
	if ready && !p.prepared {
		p.prepared = true
		// Loading a source can reset the engine's playback rate.
		if p.playing && p.rate != 1 {
			v.SetRate(p.rate)
		}
	}
	if ready && p.seek != nil && p.seek.sent.IsZero() {
		p.sendSeek(now)
	}
	s := platformVideoState{Ready: ready, Duration: v.Duration(), Position: v.Position(), Ended: v.Ended()}
	if q := p.seek; q != nil {
		elapsed := now.Sub(q.sent)
		switch {
		case q.sent.IsZero():
			s.Position = q.target
		case elapsed >= mfSeekGuard:
			p.seek = nil
		default:
			// MF returns the requested time before SEEKED. Even a matching
			// sample can be followed by the old position or a late EOS.
			limit := q.target + 250*time.Millisecond
			if p.playing {
				limit += time.Duration(float64(elapsed) * p.rate)
			}
			if !s.Ended && s.Position >= q.shown && s.Position <= limit {
				q.shown = s.Position
			}
			s.Position = q.shown
			// MyGo latches Ended until Seek or Play. Clear a stale EOS
			// once, without restarting a genuine seek to the end.
			if s.Ended && !q.retried && s.Duration > limit {
				q.retried = true
				p.sendSeek(now)
				if p.playing {
					v.Play()
					v.SetRate(p.rate)
				}
			}
			s.Ended = false
		}
	}
	s.Playing = ready && p.playing && v.Playing() && !s.Ended
	buffer := mediaBuffer{waiting: p.playing && !s.Ended && (!ready || v.Buffering())}
	if s.Playing && !buffer.waiting && p.seek == nil {
		buffer.end = mfBufferedUntil(v.NativePlayer(), s.Position)
	}
	return s, buffer
}

func (p *mfPlayer) close() {
	if p != nil && p.player != nil {
		p.player.Close()
		p.player = nil
		p.seek = nil
	}
}
