//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/videoplayer"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
)

type platformVideoState = videoplayer.State

func (p *platformPlayer) stagePlayback()                        {}
func (p *platformPlayer) stageReady(st platformVideoState) bool { return st.Ready }
func (a *app) watchDesktopPreload()                             {}
func preloadNetworkAllowed(ctx context.Context) bool {
	var ok bool
	return mygo.Native(moonAndroidPlugin).Call(ctx, "videoWifi", nil, &ok) == nil && ok
}

type nativePlayback interface {
	ui.NativeWebView
	Play()
	Pause()
	Seek(time.Duration)
	SetRate(float64)
	OnState(func(platformVideoState))
	Destroy()
}

type platformPlayer struct{ nativePlayback }

func newForegroundPlayer(win *mygo.Window, source string, tvbox, live bool) (*platformPlayer, error) {
	return newPlatformPlayer(win, source, tvbox, live)
}

func (p *platformPlayer) surface(frame s.Attr, _ androidPlayback, _ *ui.Signal[platformVideoState]) {
	ui.WebView(p.view()).Style(frame)
}

const maxEpisodeJPEG = 512 << 10

func (p *platformPlayer) episodeBox() *boxPlayer {
	if runtime.GOOS != "android" || p == nil {
		return nil
	}
	box, _ := p.nativePlayback.(*boxPlayer)
	if box == nil || box.PluginView == nil || box.disposed.Load() {
		return nil
	}
	return box
}

func (p *platformPlayer) captureEpisodeFrame(ctx context.Context) []byte {
	box := p.episodeBox()
	if box == nil || ctx.Err() != nil {
		return nil
	}
	var jpeg []byte // encoding/json decodes the Android Base64 string.
	args := map[string]any{"id": box.ID, "op": "captureEpisodeFrame"}
	if mygo.Native(moonAndroidPlugin).Call(ctx, "boxCommand", args, &jpeg) != nil ||
		ctx.Err() != nil || box.disposed.Load() || len(jpeg) == 0 || len(jpeg) > maxEpisodeJPEG {
		return nil
	}
	return jpeg
}

func (p *platformPlayer) presentEpisodeFrame(jpeg []byte) {
	box := p.episodeBox()
	if box == nil || len(jpeg) == 0 || len(jpeg) > maxEpisodeJPEG {
		return
	}
	box.command("presentEpisodeFrame", append([]byte(nil), jpeg...))
}

func (p *platformPlayer) setCaption(string) {}

// Android uses the MediaPlayer track picker in mobile_audio.go.
func (p *platformPlayer) audioTools(*vodRecorder) {}

func (p *platformPlayer) audioRestore(rec *vodRecorder) func() {
	box, ok := p.nativePlayback.(*boxPlayer)
	key := rec.audioChoice()
	if !ok || key == "" {
		return nil
	}
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	return func() {
		go func() {
			ctx, cancel := context.WithTimeout(life, 5*time.Second)
			defer cancel()
			var out audioTrackList
			args := map[string]any{"id": box.ID, "op": "restoreAudio"}
			plugin := mygo.Native(moonAndroidPlugin)
			if plugin.Call(ctx, "boxCommand", args, &out) != nil {
				return
			}
			i := preferredTrack(key, out.Tracks, func(t nativeAudioTrack) string { return t.Language })
			if i >= 0 && !out.Tracks[i].Selected {
				args["generation"], args["index"] = out.Generation, out.Tracks[i].Index
				_ = plugin.Call(ctx, "boxCommand", args, nil)
			}
		}()
	}
}

func configurePlatform() {}

func platformMediaURLProblem(source, site string) string { return mediaURLProblem(source, site) }

func newPlatformPlayer(win *mygo.Window, source string, tvbox, live bool) (*platformPlayer, error) {
	if tvbox && runtime.GOOS == "android" {
		v, err := mygo.NewPluginView(win, "moonvideo", map[string]any{"source": source, "live": live})
		if err != nil {
			return nil, err
		}
		p := &boxPlayer{PluginView: v}
		p.off = mygo.Native(moonAndroidPlugin).On("boxState", p.receive)
		return &platformPlayer{p}, nil
	}
	player, err := videoplayer.New(win, source, videoplayer.Options{})
	if err != nil {
		return nil, err
	}
	return &platformPlayer{player}, nil
}

func (p *platformPlayer) view() ui.NativeWebView { return p.nativePlayback }

func (p *platformPlayer) bindVolume(sessionStore) func() { return nil }

func (p *platformPlayer) textTarget() (int, func(string, any)) {
	if b, ok := p.nativePlayback.(*boxPlayer); ok {
		return b.ID, b.command
	}
	return 0, nil
}

// Media3 shares the existing MyGo control surface. Commands must arrive
// in order, especially a resume seek followed by play or release.
type boxPlayer struct {
	*mygo.PluginView
	disposed    atomic.Bool
	mu          sync.Mutex
	last        chan struct{}
	bufferState mediaBuffer
	liveMeter   *liveRateMeter
	audioEpoch  int64
	heldBack    bool
	audioChange func(heldBack, stopped bool)
	listeners   []func(platformVideoState)
	off         func()
}

func (p *platformPlayer) watchAudioFocus(fn func(heldBack, stopped bool)) bool {
	box, ok := p.nativePlayback.(*boxPlayer)
	if ok {
		box.mu.Lock()
		box.audioChange = fn
		box.mu.Unlock()
	}
	return ok
}

func (p *boxPlayer) receive(b []byte) {
	var s struct {
		AudioEpoch            int64
		FocusHeldBack         bool
		Buffering             bool
		BufferedPosition      int64
		LiveInfo              *liveStreamSample
		ID, Width, Height     int
		Ready, Playing, Ended bool
		Position, Duration    int64
		Error                 string
	}
	if json.Unmarshal(b, &s) != nil || s.ID != p.ID {
		return
	}
	st := platformVideoState{Ready: s.Ready, Playing: s.Playing, Ended: s.Ended, Width: s.Width, Height: s.Height, Position: time.Duration(s.Position) * time.Millisecond, Duration: time.Duration(s.Duration) * time.Millisecond, Error: s.Error}
	p.mu.Lock()
	if s.AudioEpoch < p.audioEpoch {
		p.mu.Unlock()
		return
	}
	stopped := s.AudioEpoch > p.audioEpoch
	changed := stopped || p.heldBack != s.FocusHeldBack
	p.audioEpoch, p.heldBack = s.AudioEpoch, s.FocusHeldBack
	audioChange := p.audioChange
	p.bufferState = mediaBuffer{s.Buffering, time.Duration(s.BufferedPosition) * time.Millisecond}
	if s.LiveInfo != nil {
		if p.liveMeter == nil {
			p.liveMeter = new(liveRateMeter)
		}
		p.liveMeter.add(*s.LiveInfo)
	}
	list := append([]func(platformVideoState){}, p.listeners...)
	p.mu.Unlock()
	if changed && audioChange != nil {
		audioChange(s.FocusHeldBack, stopped)
	}
	for _, fn := range list {
		fn(st)
	}
}

func (p *boxPlayer) liveSnapshot() liveStreamInfo {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.liveMeter == nil {
		return liveStreamInfo{}
	}
	return p.liveMeter.info
}

func (p *platformPlayer) mediaBuffer() mediaBuffer {
	if box, ok := p.nativePlayback.(*boxPlayer); ok {
		box.mu.Lock()
		defer box.mu.Unlock()
		return box.bufferState
	}
	return mediaBuffer{}
}

func (p *boxPlayer) OnState(fn func(platformVideoState)) {
	p.mu.Lock()
	p.listeners = append(p.listeners, fn)
	p.mu.Unlock()
}
func (p *boxPlayer) command(op string, value any) {
	p.mu.Lock()
	before, done := p.last, make(chan struct{})
	epoch := p.audioEpoch
	p.last = done
	p.mu.Unlock()
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		if op == "presentEpisodeFrame" && p.disposed.Load() {
			return
		}
		mygo.Native(moonAndroidPlugin).Call(context.Background(), "boxCommand", map[string]any{"id": p.ID, "op": op, "value": value, "audioEpoch": epoch}, nil)
	}()
}
func (p *boxPlayer) Play()                { p.command("play", true) }
func (p *boxPlayer) Pause()               { p.command("play", false) }
func (p *boxPlayer) Seek(d time.Duration) { p.command("seek", d.Milliseconds()) }
func (p *boxPlayer) SetRate(n float64)    { p.command("rate", n) }
func (p *boxPlayer) Destroy() {
	if p.disposed.Swap(true) {
		return
	}
	p.off()
	p.command("dispose", nil)
	p.PluginView.Destroy()
}
