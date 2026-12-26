package main

import (
	"context"
	"encoding/json"
	"net/url"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (c *apiClient) episodeDetails(ctx context.Context, item searchResult, index int) (searchResult, error) {
	if err := ctx.Err(); err != nil {
		return searchResult{}, err
	}
	if item.Source == shortDramaSource {
		return c.shortDramaEpisode(ctx, item, index)
	}
	d, reused := c.takeSearchEpisode(item, index)
	var err error
	if !reused {
		d, err = c.playableDetail(ctx, item.Source, item.ID, true, index)
	}
	if err == nil && item.Source != "directplay" {
		err = c.resolveScript(ctx, &d, index)
		d.short = item.short
	}
	return d, err
}

type preparedEpisode struct {
	client  *apiClient
	detail  searchResult
	index   int
	media   string
	player  *platformPlayer
	state   platformVideoState
	expires time.Time
	readyBy time.Time
	stop    func()
}

func (p *preparedEpisode) release() {
	if p == nil {
		return
	}
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
	if p.player != nil {
		p.player.Destroy()
		p.player = nil
	}
}
func (p *preparedEpisode) matches(client *apiClient, item searchResult, index int) bool {
	return p != nil && p.client == client && p.index == index && p.detail.Source == item.Source && p.detail.ID == item.ID &&
		p.detail.short == item.short && !client.scope.special(item.Source) && p.player != nil && p.state.Ready && !p.state.Ended && !p.state.Playing && p.state.Error == "" && p.state.Duration > 0 && time.Now().Before(p.expires)
}
func (a *app) takePrepared(item searchResult, index int) *preparedEpisode {
	p := a.prepared
	a.prepared = nil
	if !p.matches(a.api, item, index) {
		p.release()
		return nil
	}
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
	return p
}

type episodeBuffer struct {
	target     int // -1 when no eligible next episode exists
	view       *ui.Context
	current    searchResult
	client     *apiClient
	staged     *ui.Signal[*preparedEpisode]
	cancel     context.CancelFunc
	attempts   int
	previous   time.Duration
	retryAfter time.Time
}

// The network can change while the prepared player is between two routes.
func (a *app) setPreloadWifi(allowed bool) {
	a.preloadWifi.Set(allowed)
	if !allowed && a.prepared != nil {
		a.prepared.release()
		a.prepared = nil
	}
}

func (b *episodeBuffer) watchNetwork(wifi *ui.Signal[bool]) {
	ui.Effect(func() {
		if wifi == nil || !wifi.Get() {
			b.drop()
		}
	})
}

// Follow the same episode as auto-next. A prepared player starts at zero,
// so it cannot be reused when the next episode has a saved position.
func (b *episodeBuffer) retarget(current int, episodes *phoneEpisodeView) {
	target := nextVisible(current, len(b.current.Episodes), episodes.hidden.Get())
	// A short-drama slot is intentionally empty until its episode is resolved.
	canResolve := b.current.short && b.current.Source == shortDramaSource && target >= 0 && target < len(b.current.Episodes)
	if (!canResolve && !hasPlaybackEpisode(b.current, target)) || episodes.resume(target) > 0 {
		target = -1
	}
	if b.target == target {
		return
	}
	b.drop()
	b.target = target
	b.attempts = 0
	b.retryAfter = time.Time{}
}

func (b *episodeBuffer) drop() {
	if b == nil {
		return
	}
	if b.cancel != nil {
		b.cancel()
		b.cancel = nil
	}
	p := b.staged.Peek()
	b.staged.Set(nil)
	p.release()
}

func (b *episodeBuffer) handoff(a *app, target int) {
	if b == nil || target < 0 || target != b.target {
		return
	}
	p := b.staged.Peek()
	if !p.matches(a.api, b.current, target) {
		return
	}
	b.staged.Set(nil)
	b.drop()
	a.prepared.release()
	p.detail.skip = b.current.skip
	a.prepared = p
	p.stop()
	p.stop = b.view.After(2*time.Second, func() {
		if a.prepared == p {
			a.prepared = nil
			p.release()
		}
	})
}

func wifiForVideo(ctx context.Context) bool {
	var ok bool
	return mygo.Native(moonAndroidPlugin).Call(ctx, "videoWifi", nil, &ok) == nil && ok
}

func supportedPreload(raw, site string) bool {
	if mediaURLProblem(raw, site) != "" {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && (isDirectVideoFile(u.Path) || isPlaylist(raw) || isSiteHLSPlayback(raw, site))
}

func nearEpisodeEnd(position, duration time.Duration) bool {
	return duration > 0 && position >= duration-duration/10 && position < duration
}

// A short drama can end before a 90% trigger could prepare anything. Give
// it at most the last 15s, only after sustained playback and enough buffer.
func preloadWindow(short bool, position, duration time.Duration, buffered int) bool {
	if !short {
		return nearEpisodeEnd(position, duration)
	}
	return position >= 3*time.Second && position < duration && position >= duration-duration/3 &&
		duration-position <= 15*time.Second && buffered >= 95
}

// Measure the remaining time in wall-clock seconds at the current speed.
// Only compete for bandwidth if eight seconds of playback (or the whole
// remaining episode) are buffered. Never infer spare capacity from -1.
func preloadBudget(short bool, position, duration time.Duration, buffered int, speed float64, end time.Duration) bool {
	if buffered < 0 || buffered > 100 || speed <= 0 || end <= position || end > duration ||
		!preloadWindow(short, position, end, buffered) {
		return false
	}
	remaining := end - position
	if remaining > time.Duration(float64(45*time.Second)*speed) {
		return false
	}
	ahead := duration*time.Duration(buffered)/100 - position
	return ahead >= min(time.Duration(float64(8*time.Second)*speed), remaining)
}

// Only one non-playing TextureView. A URL alone does not prepare MyGo's
// MediaPlayer. Keep its Surface attached and hand that exact player over.
func (b *episodeBuffer) tick(a *app, cur platformVideoState, buffered int, speed float64, outro time.Duration) {
	if b == nil || b.target < 0 || cur.Ended {
		return
	}
	advancing := cur.Position > b.previous && b.previous > 0
	b.previous = cur.Position
	if !cur.Playing || a.preloadWifi == nil || !a.preloadWifi.Peek() {
		b.drop()
		return
	}
	end := cur.Duration
	if outro > 0 && outro < end {
		end -= outro
	}
	// Auto-skip is about to seek to the end. Preserve the handoff.
	if cur.Position >= end {
		return
	}
	if !preloadBudget(b.current.short, cur.Position, cur.Duration, buffered, speed, end) {
		b.drop()
		return
	}
	// A pause, seek or low buffer can interrupt the first attempt. Allow
	// one more after playback stabilizes, never parallel or unbounded retries.
	if !advancing || b.cancel != nil || b.attempts >= 2 || a.api != b.client || time.Now().Before(b.retryAfter) {
		return
	}
	b.attempts++
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel = cancel
	view := b.view
	client, item, index := b.client, b.current, b.target
	go func() {
		work, stop := context.WithTimeout(ctx, androidSourceTimeout)
		defer stop()
		d, media := client.preloadMedia(work, item, index)
		view.Post(func() {
			if ctx.Err() != nil {
				return
			}
			if a.api != client || !a.preloadWifi.Peek() || !mygo.App.IsActive() || a.inPip() {
				b.drop()
				return
			}
			if media == "" {
				b.failed()
				return
			}
			player, err := newPlatformPlayer(a.win, media)
			if err != nil {
				b.failed()
				return
			}
			p := &preparedEpisode{client: client, detail: d, index: index, media: media, player: player, expires: time.Now().Add(5 * time.Minute), readyBy: time.Now().Add(12 * time.Second)}
			player.OnState(func(st platformVideoState) {
				if p.player != nil {
					p.state = st
				}
			})
			b.staged.Set(p)
			var monitor func()
			monitor = func() {
				if ctx.Err() != nil {
					return
				}
				if time.Now().After(p.expires) || p.state.Playing || p.state.Error != "" || (!p.state.Ready && time.Now().After(p.readyBy)) {
					b.failed()
					return
				}
				p.stop = view.After(2*time.Second, monitor)
			}
			p.stop = view.After(2*time.Second, monitor)
		})
	}()
}

func (b *episodeBuffer) failed() {
	b.drop()
	b.retryAfter = time.Now().Add(4 * time.Second)
}

func (c *apiClient) preloadMedia(ctx context.Context, item searchResult, index int) (searchResult, string) {
	if wifiForVideo(ctx) {
		if d, ok := c.preloadDetail(ctx, item, index); ok {
			media := c.vodURL(&d, index)
			if supportedPreload(media, c.base) && wifiForVideo(ctx) {
				return d, media
			}
		}
	}
	return searchResult{}, ""
}

func (c *apiClient) preloadDetail(ctx context.Context, item searchResult, index int) (searchResult, bool) {
	d := item
	var err error
	switch {
	case item.short && item.Source == shortDramaSource:
		d, err = c.resolveDramaEpisode(ctx, item, index, true)
		if err != nil || d.Source != item.Source || d.ID != item.ID || !compatibleTitle(item, d) || !sameEpisode(item, d, index) {
			return searchResult{}, false
		}
	case !item.short:
		d, err = c.episodeDetails(ctx, item, index)
		if err != nil || !sameAndroidTitle(item, d) {
			return searchResult{}, false
		}
	}
	if ctx.Err() != nil || !hasPlaybackEpisode(d, index) {
		return searchResult{}, false
	}
	d.Source, d.ID, d.skip = item.Source, item.ID, item.skip
	return d, true
}

func (b *episodeBuffer) draw() {
	if b == nil {
		return
	}
	ui.Dynamic(func() {
		if p := b.staged.Get(); p != nil {
			badge := s.Of(s.Position(s.Absolute), s.Left(0), s.Top(0), s.Width(2), s.Height(2))
			ui.WebView(p.player.view()).Style(badge)
			ui.Box().PassThrough(true).Style(badge, s.Background(s.Hex("#000000")))
		}
	})
}

// Read the platform's own forward buffer without replacing its data source.
var bufferGeneration int

func watchVideoBuffer(render *phoneRender, live bool) (*ui.Signal[int], func()) {
	view := ui.Current()
	bufferGeneration++
	key := bufferGeneration
	percent := ui.NewSignal(-1)
	ctx, stop := context.WithCancel(context.Background())
	off := mygo.Native(moonAndroidPlugin).On("videoBuffer", func(data []byte) {
		var event struct{ Key, Percent int }
		if ctx.Err() == nil && json.Unmarshal(data, &event) == nil && event.Key == key {
			percent.Set(min(100, max(0, event.Percent)))
		}
	})
	ui.OnCleanup(func() { stop(); off(); render.release(key) })
	return percent, func() {
		go func() {
			request, end := context.WithTimeout(ctx, 2*time.Second)
			defer end()
			// A prepared player can become ready before its 2dp staging view
			// has been replaced by the visible TextureView.
			for attempt := 0; attempt < 4; attempt++ {
				if attempt > 0 {
					select {
					case <-request.Done():
						return
					case <-time.After(150 * time.Millisecond):
					}
				}
				var ok bool
				if mygo.Native(moonAndroidPlugin).Call(request, "videoBuffer", map[string]any{"key": key, "live": live}, &ok) == nil && ok {
					view.Post(func() {
						if ctx.Err() == nil {
							render.bind(key)
						}
					})
					return
				}
			}
			view.Post(func() {
				if render != nil && ctx.Err() == nil {
					render.unavailable()
				}
			})
		}()
	}
}
