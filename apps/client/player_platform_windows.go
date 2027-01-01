package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"image/png"
	"io/fs"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

//go:embed windows-player/index.html windows-player/player.js windows-player/player.css windows-player/hls.min.js windows-player/LICENSE
//go:embed windows-player/dash.mediaplayer.min.js windows-player/dash.LICENSE.md windows-player/dash.mediaplayer.min.js.LICENSE.txt
var windowsPlayerFiles embed.FS

// The embedded file server redirects /index.html to the root document.
const playerDocument = "mygo://localhost/"

// WebView2 maps the embedded MyGo scheme to http://mygo.localhost.
const playerGuard = `location.origin === "http://mygo.localhost" &&
	location.pathname === "/" && window.moonPlayer`

const maxEpisodeJPEG = 512 << 10

type episodeCapture struct {
	ctx    context.Context
	result chan []byte
}

func configurePlatform() {
	assets, err := fs.Sub(windowsPlayerFiles, "windows-player")
	if err != nil {
		panic(err)
	}
	mygo.App.SetName("GoTube")
	mygo.SetFrontend(assets)
}

func platformMediaURLProblem(source, site string) string {
	if problem := mediaURLProblem(source, site); problem != "" {
		return problem
	}
	target, _ := url.Parse(strings.TrimSpace(source))
	base, _ := url.Parse(site)
	if base != nil && strings.EqualFold(target.Host, base.Host) && strings.HasSuffix(target.Path, "/api/proxy-m3u8") {
		return "Windows 播放器需要允许跨域访问的 HTTPS 直链，请更换片源。"
	}
	return ""
}

type platformVideoState struct {
	Ready, Playing, Ended bool
	Position, Duration    time.Duration
	Error                 string
}

type playerCommand struct {
	ID    uint64  `json:"id"`
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

type playerReport struct {
	Buffering             bool
	BufferedPosition      int64
	Audio                 []webAudioTrack
	Ready, Playing, Ended bool
	Position, Duration    float64
	Error                 string
}

type webAudioTrack struct {
	Label    string
	Selected bool
}

func (p *platformPlayer) audioRestore(*vodRecorder) func() { return nil }
func (p *platformPlayer) audioTools(rec *vodRecorder) {
	restored := false
	ui.Dynamic(func() {
		tracks := p.audio.Get()
		if len(tracks) < 2 {
			return
		}
		if !restored {
			restored = true
			if i := preferredTrack(rec.audioChoice(), tracks, func(t webAudioTrack) string { return t.Label }); i >= 0 && !tracks[i].Selected {
				p.command("audio", float64(i))
			}
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			for i, t := range tracks {
				label := "音轨 " + strconv.Itoa(i+1) + " · " + firstNonempty(watchText(t.Label), "未知语言")
				if t.Selected {
					label += "  ✓"
				}
				ui.Button(label).Style(touchStyle).Disabled(t.Selected).OnClick(func() {
					if slices.Equal(tracks, p.audio.Peek()) {
						rec.rememberAudio(t.Label)
						p.command("audio", float64(i))
					}
				})
			}
		})
	})
}

type platformPlayer struct {
	native     *mfPlayer
	split      *splitAudio
	splitHeld  bool
	live       bool
	nativeView *ui.Signal[bool]
	lastNative platformVideoState
	audio      *ui.Signal[[]webAudioTrack]
	win        *mygo.Window
	web        *mygo.WebView
	source     string
	cancel     context.CancelFunc
	receive    func(platformVideoState)

	mu             sync.Mutex
	staging        bool
	nextID         uint64
	pending        []playerCommand
	caption        string
	pictureChanged chan struct{}
	captures       chan episodeCapture
	episodeFrame   []byte
	shown          *media.SubtitlePicture // owned by the polling goroutine
	bufferState    mediaBuffer
}

type webSubtitlePart struct {
	X, Y, W, H int
	PNG        []byte
}

type webSubtitlePicture struct {
	W, H  int
	Parts []webSubtitlePart
}

// An omitted update keeps the previous picture. An empty update clears it.
func pictureUpdate(pic, shown *media.SubtitlePicture) *webSubtitlePicture {
	if pic == shown {
		return nil
	}
	if pic == nil {
		return &webSubtitlePicture{}
	}
	out := &webSubtitlePicture{W: pic.W, H: pic.H}
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	for _, part := range pic.Parts {
		var buf bytes.Buffer
		if encoder.Encode(&buf, part.Image) != nil {
			return &webSubtitlePicture{}
		}
		out.Parts = append(out.Parts, webSubtitlePart{part.X, part.Y, part.Image.Rect.Dx(), part.Image.Rect.Dy(), buf.Bytes()})
	}
	return out
}

func (p *platformPlayer) setCaption(text string) {
	p.mu.Lock()
	if text != p.caption && (strings.HasPrefix(text, picturePrefix) || strings.HasPrefix(p.caption, picturePrefix)) {
		// Deliver a newly decoded frame without waiting another polling interval.
		select {
		case p.pictureChanged <- struct{}{}:
		default:
		}
	}
	p.caption = text
	p.mu.Unlock()
}

func newPlatformPlayer(win *mygo.Window, source string, _, _ bool) (*platformPlayer, error) {
	p := windowsPlayer(win, source)
	if err := p.openWeb(); err != nil {
		return nil, err
	}
	return p, nil
}

func (p *platformPlayer) openWeb() error {
	win := p.win
	web, err := win.NewWebView(mygo.WebViewOptions{
		BackgroundColor: "#000000",
		Page:            mygo.PageOptions{Untrusted: true},
	})
	if err != nil {
		return err
	}
	page := web.Page()
	page.OnWillNavigate(func(event *mygo.NavigateEvent) {
		if event.URL != playerDocument {
			event.PreventDefault()
		}
	})
	if err := page.LoadURL(playerDocument); err != nil {
		web.Destroy()
		return err
	}
	p.web = web
	return nil
}

func windowsPlayer(win *mygo.Window, source string) *platformPlayer {
	return &platformPlayer{
		win: win, source: source,
		pictureChanged: make(chan struct{}, 1), captures: make(chan episodeCapture),
		audio: ui.NewSignalFunc([]webAudioTrack(nil), slices.Equal[[]webAudioTrack]),
	}
}

// EvalContext can still wait for main-thread dispatch. Keep that work on
// the existing polling goroutine and bound both waits, even during Destroy.
func (p *platformPlayer) captureEpisodeFrame(ctx context.Context) []byte {
	ctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	defer cancel()
	req := episodeCapture{ctx, make(chan []byte, 1)}
	select {
	case p.captures <- req:
	case <-ctx.Done():
		return nil
	}
	select {
	case frame := <-req.result:
		return frame
	case <-ctx.Done():
		return nil
	}
}

func (p *platformPlayer) readEpisodeFrame(ctx context.Context) []byte {
	if ctx.Err() != nil {
		return nil
	}
	value, err := p.web.Page().EvalContext(ctx, playerGuard+` ? window.moonPlayer.captureFrame() : null`)
	data, ok := value.(string)
	if err != nil || !ok || len(data) > base64.StdEncoding.EncodedLen(maxEpisodeJPEG) {
		return nil
	}
	frame, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(frame) > maxEpisodeJPEG || !bytes.HasPrefix(frame, []byte{0xff, 0xd8, 0xff}) {
		return nil
	}
	return frame
}

func (p *platformPlayer) presentEpisodeFrame(jpeg []byte) {
	if len(jpeg) == 0 || len(jpeg) > maxEpisodeJPEG {
		return
	}
	p.mu.Lock()
	p.episodeFrame = bytes.Clone(jpeg)
	p.mu.Unlock()
	select {
	case p.pictureChanged <- struct{}{}:
	default:
	}
}

func (p *platformPlayer) view() ui.NativeWebView { return p.web }

func (p *platformPlayer) Play()                 { p.command("play", 0) }
func (p *platformPlayer) Pause()                { p.command("pause", 0) }
func (p *platformPlayer) Seek(to time.Duration) { p.command("seek", to.Seconds()) }
func (p *platformPlayer) SetRate(rate float64)  { p.command("rate", rate) }

func (p *platformPlayer) command(name string, value float64) {
	// Commands originate on the UI thread. Retain their latest values in
	// the regular queue so a WebView handoff can restore playback intent.
	if p.native != nil {
		if p.split != nil {
			p.split.command(name, value)
			// Arm both clocks before releasing the picture. Keep the user's
			// play intent separate from this temporary decoder hold.
			if name == "seek" || name == "play" && !p.native.playing {
				p.splitHeld = true
				p.native.player.Pause()
			}
		}
		if p.splitHeld && name == "play" {
			p.native.playing = true
		} else if p.split == nil || name != "volume" && name != "muted" {
			p.native.command(name, value)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextID++
	// Keep only the latest pending command of each kind.
	for i, cmd := range p.pending {
		if cmd.Name == name || (name == "play" && cmd.Name == "pause") || (name == "pause" && cmd.Name == "play") {
			p.pending = append(p.pending[:i], p.pending[i+1:]...)
			break
		}
	}
	p.pending = append(p.pending, playerCommand{p.nextID, name, value})
}

func (p *platformPlayer) OnState(receive func(platformVideoState)) {
	// A staged WebView keeps its document and polling goroutine on handoff.
	// Both callbacks run on the UI thread. Discard any in-flight staging
	// report once playback has taken ownership of the player.
	p.receive = receive
	if p.cancel != nil {
		p.mu.Lock()
		p.staging = false
		p.mu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	if p.native != nil {
		p.watchNative(ctx)
		return
	}
	p.watchWeb(ctx)
}

func (p *platformPlayer) watchWeb(ctx context.Context) {
	go func() {
		ticks := time.NewTicker(250 * time.Millisecond)
		defer ticks.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case req := <-p.captures:
				req.result <- p.readEpisodeFrame(req.ctx)
				continue
			case <-ticks.C:
			case <-p.pictureChanged:
			}
			p.mu.Lock()
			staged := p.staging
			p.mu.Unlock()
			state, tracks, ok := p.poll(ctx, staged)
			if ok {
				p.win.Update(func() {
					if ctx.Err() == nil && staged == p.staging {
						p.audio.Set(tracks)
						p.receive(state)
					}
				})
			}
		}
	}()
}

func (p *platformPlayer) poll(ctx context.Context, staging bool) (platformVideoState, []webAudioTrack, bool) {
	p.mu.Lock()
	if staging != p.staging {
		p.mu.Unlock()
		return platformVideoState{}, nil, false
	}
	commands := append([]playerCommand{}, p.pending...)
	if staging {
		// bindVolume can enqueue its initial command just before promotion.
		commands = commands[:0]
	}
	caption := p.caption
	frame := p.episodeFrame
	if staging {
		frame = nil
	}
	p.mu.Unlock()
	pic, picture := captionPicture(caption)
	if picture {
		caption = ""
	}
	payload, err := json.Marshal(struct {
		Source   string              `json:"source"`
		Staging  bool                `json:"staging"`
		Commands []playerCommand     `json:"commands"`
		Caption  string              `json:"caption"`
		Picture  *webSubtitlePicture `json:"picture,omitempty"`
		Frame    []byte              `json:"frame,omitempty"`
	}{p.source, staging, commands, caption, pictureUpdate(pic, p.shown), frame})
	if err != nil {
		return platformVideoState{}, nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Do not deliver the media URL or commands to any other document.
	value, err := p.web.Page().EvalContext(ctx, playerGuard+` ? window.moonPlayer(`+string(payload)+`) : null`)
	if err != nil || value == nil {
		return platformVideoState{}, nil, false
	}
	result, ok := value.(string)
	if !ok {
		return platformVideoState{}, nil, false
	}
	var report playerReport
	if json.Unmarshal([]byte(result), &report) != nil {
		return platformVideoState{}, nil, false
	}
	p.shown = pic
	p.mu.Lock()
	if frame != nil {
		p.episodeFrame = nil
	}
	p.bufferState = mediaBuffer{report.Buffering, time.Duration(report.BufferedPosition) * time.Millisecond}
	if len(commands) > 0 {
		ack := commands[len(commands)-1].ID
		p.acknowledge(ack)
	}
	p.mu.Unlock()
	return platformVideoState{
		Ready: report.Ready, Playing: report.Playing, Ended: report.Ended, Error: report.Error,
		Position: time.Duration(report.Position * float64(time.Second)),
		Duration: time.Duration(report.Duration * float64(time.Second)),
	}, report.Audio, true
}

func (p *platformPlayer) mediaBuffer() mediaBuffer {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.bufferState
}

func (p *platformPlayer) Destroy() {
	if p.cancel != nil {
		p.cancel()
	}
	p.receive = nil
	p.closeSplit()
	if p.native != nil {
		p.native.close()
		p.native = nil
	}
	if p.web != nil {
		p.web.Destroy()
	}
}
