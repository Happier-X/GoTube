package main

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/video"
)

// Main thread only. An unmounted audio-only player never publishes a first
// picture, so poll its borrowed IMFMediaEngine directly (mfmediaengine.h).
const (
	splitGetError      = 3
	splitGetErrorCode  = 3 // IMFMediaError
	splitGetReadyState = 14
	splitIsSeeking     = 15
	splitIsEnded       = 27
	splitPlay          = 32
	splitHasAudio      = 39
	splitCurrentData   = 2
)

func splitProperty(engine uintptr, slot int) uint32 {
	v, _, _ := syscall.SyscallN(mfMethod(engine, slot), engine)
	return uint32(v)
}

func splitStatus(engine uintptr) (bool, error) {
	if engine == 0 {
		return false, errors.New("split audio: missing media engine")
	}
	var problem uintptr
	hr, _, _ := syscall.SyscallN(mfMethod(engine, splitGetError), engine, uintptr(unsafe.Pointer(&problem)))
	if int32(hr) < 0 {
		return false, fmt.Errorf("split audio: GetError HRESULT %#x", uint32(hr))
	}
	if problem != 0 {
		defer syscall.SyscallN(mfMethod(problem, mfRelease), problem)
		return false, fmt.Errorf("split audio: Media Foundation error %d", uint16(splitProperty(problem, splitGetErrorCode)))
	}
	if uint16(splitProperty(engine, splitGetReadyState)) < splitCurrentData {
		return false, nil
	}
	if splitProperty(engine, splitHasAudio) == 0 {
		return false, errors.New("split audio: no audio stream")
	}
	return true, nil
}

type splitAudio struct {
	player               *ui.VideoPlayer
	waitingSince, sought time.Time
	failure              error
	paused, pending      bool
	target               time.Duration
	rate, applied        float64
	clock                splitClock
}

func openSplitAudio(src string) (*splitAudio, error) {
	src = strings.TrimSpace(src)
	if src == "" || strings.ContainsRune(src, 0) {
		return nil, errors.New("split audio: invalid source")
	}
	p, err := video.OpenURL(src)
	if err != nil {
		return nil, err
	}
	p.Pause()
	return &splitAudio{player: p, rate: 1, waitingSince: time.Now()}, nil
}

func (a *splitAudio) command(name string, value float64) {
	if a == nil || a.player == nil || a.failure != nil || math.IsNaN(value) || math.IsInf(value, 0) {
		return
	}
	switch name {
	case "play":
		a.paused = false
	case "pause":
		a.paused = true
		a.stop()
	case "seek":
		if value >= float64(math.MaxInt64)/float64(time.Second) {
			return
		}
		a.stop()
		a.pending = true
		a.target = time.Duration(max(0, value) * float64(time.Second))
	case "rate":
		if value > 0 && a.rate != value {
			a.rate = value
			a.clock = splitClock{}
		}
	case "volume":
		a.player.SetVolume(min(1, max(0, value)))
	case "muted":
		a.player.SetMuted(value != 0)
	}
}

func (a *splitAudio) stop() {
	if a.player.Playing() {
		a.player.Pause()
	}
	a.clock = splitClock{}
}

func (a *splitAudio) play() error {
	if !a.player.Playing() {
		// MyGo keeps unmounted players held. Play updates its paused flag,
		// but only the native call starts the hidden engine.
		a.player.Play()
		hr := splitProperty(a.player.NativePlayer(), splitPlay)
		if int32(hr) < 0 {
			a.stop()
			a.failure = fmt.Errorf("split audio: Play HRESULT %#x", hr)
			return a.failure
		}
	}

	return nil
}

func (a *splitAudio) seek(now time.Time, target time.Duration) {
	// SetRate can cause its own seek. Apply the rate before the destination.
	if a.applied != a.rate {
		a.player.SetRate(a.rate)
		a.applied = a.rate
	}
	a.player.Seek(target)
	a.sought = now
}

func (a *splitAudio) sync(st platformVideoState, buffer mediaBuffer) (bool, error) {
	if a == nil || a.player == nil {
		return false, nil
	}
	if a.failure != nil {
		return false, a.failure
	}
	now := time.Now()
	p := a.player
	engine := p.NativePlayer()
	hold := a.paused || !st.Ready || !st.Playing || st.Ended || st.Error != "" || buffer.waiting
	ready, err := splitStatus(engine)
	if !ready || splitProperty(engine, splitIsSeeking) != 0 {
		// MF may internally seek on a rate change. Pausing during that
		// transition can starve playback and cause repeated corrections.
		if a.waitingSince.IsZero() {
			a.waitingSince = now
		}
		if err == nil && now.Sub(a.waitingSince) >= mfStartupTimeout {
			err = errors.New("split audio: timed out waiting for audio data")
		}
		if err != nil || hold {
			a.stop()
		}
		a.failure = err
		return false, err
	}
	a.waitingSince = time.Time{}
	// Coalesce scrubbing commands. Only an explicit seek may replay sound.
	if a.pending {
		a.pending = false
		a.seek(now, a.target)
		// Stay paused until a later poll confirms both clocks are ready.
		return false, nil
	}
	if hold || splitProperty(engine, splitIsEnded) != 0 {
		a.stop()
		return true, nil
	}
	pos := p.Position()
	speed, catchUp := a.clock.follow(now, st.Position, pos, a.rate)
	if speed == 0 {
		if p.Playing() {
			p.Pause()
		}
		return true, nil
	}
	// A delayed SEEKED event or a starved decoder must not trigger a seek
	// every tick. Give the previous forward correction time to land.
	if catchUp && now.Sub(a.sought) >= 600*time.Millisecond {
		a.seek(now, st.Position)
	}

	if !catchUp && speed != a.applied && (speed == a.rate || math.Abs(speed-a.applied) > .02) {
		p.SetRate(speed)
		a.applied = speed
	}
	if err := a.play(); err != nil {
		return false, err
	}
	return true, nil
}

func (a *splitAudio) close() {
	if a != nil && a.player != nil {
		a.player.Close()
		a.player = nil
	}
}

type splitClock struct {
	last, anchor     time.Duration
	moved, since     time.Time
	drift, pace      float64
	holding, nudging bool
}

// follow returns zero to hold audio, or a rate and whether to seek forward.
// Measure video over several ticks so frame quantization doesn't change the
// audio rate on every poll. Discard samples across stalls and discontinuities.
func (c *splitClock) follow(now time.Time, v, a time.Duration, rate float64) (float64, bool) {
	if c.moved.IsZero() || v < c.last || v-c.last > 400*time.Millisecond && (v-c.last).Seconds() > 2*rate*now.Sub(c.moved).Seconds() {
		*c = splitClock{last: v, anchor: v, moved: now, since: now}
	} else if v > c.last {
		c.last, c.moved = v, now
		if dt := now.Sub(c.since); dt >= 500*time.Millisecond {
			sample := (v - c.anchor).Seconds() / dt.Seconds()
			c.anchor, c.since = v, now
			if sample >= .98*rate {
				c.pace = 0
			} else if sample < .96*rate || c.pace != 0 {
				c.pace = sample
			}
		}
	} else if now.Sub(c.moved) >= 200*time.Millisecond {
		c.anchor, c.since, c.pace = v, now, 0
		c.holding = true
		return 0, false
	}
	d := v - a
	if d < -400*time.Millisecond || c.holding && d < -50*time.Millisecond {
		c.holding = true
		c.drift, c.nudging = 0, false
		return 0, false
	}
	c.holding = false
	if d > 250*time.Millisecond {
		c.drift, c.nudging = 0, false
		return rate, true
	}
	if d.Abs() > 50*time.Millisecond {
		c.drift = d.Seconds()
	} else {
		c.drift += (d.Seconds() - c.drift) / 8
	}
	if c.nudging {
		c.nudging = math.Abs(c.drift) > .055
	} else {
		c.nudging = c.drift < -.085 || c.drift > .135
	}
	speed := rate
	if c.pace > 0 && c.drift < 0 && c.nudging {
		speed = c.pace
	}
	if c.nudging {
		speed *= 1 + math.Copysign(.08, c.drift)
	}
	return max(min(.5, rate), speed), false
}
