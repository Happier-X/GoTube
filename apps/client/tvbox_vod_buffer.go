package main

import (
	"context"
	"runtime"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo/ui"
)

type vodStage struct {
	cursor  vodCursor
	video   *libraryPlayback
	session *vodRecovery
}

// Stage only the selected route. No cross-subscription searches or alternate
// sites until the viewer actually tries to play this episode. Plugin grants
// need a fresh interactive check and must not be carried by a paused player.
func (p vodProfile) stageVOD(ctx context.Context, c vodCursor, quality string) *vodStage {
	src := c.film.hit.source
	if ctx.Err() != nil || src.page.grant != nil || src.page.site.Type == tvbox.SiteSpider || c.film.bookmark().VodID == "" {
		return nil
	}
	session := newVODPrimary(c.film, c.line().Flag, c.episode())
	session.preferred = quality
	v, err := session.next(ctx, p, p.api.base)
	if err != nil || ctx.Err() != nil || mkvCandidate(v.media) {
		return nil
	}
	if !supportedPreload(v.media, p.api.base) && !(runtime.GOOS == "windows" && (dashManifest(v.media) || flvVOD(v.media)) && platformMediaURLProblem(v.media, p.api.base) == "") {
		return nil
	}
	return &vodStage{c, v, session}
}
func (m *vodManager) nextBuffer(c vodCursor, quality string, prefs settings) *episodeBuffer {
	p := m.profile
	b := &episodeBuffer{target: c.index, client: p.api, view: ui.Current(), staged: ui.NewSignal[*preparedEpisode](nil), vod: func(ctx context.Context) *vodStage { return p.stageVOD(ctx, c, quality) }}
	b.prefs = prefs
	m.task.a.watchDesktopPreload()
	b.watchNetwork(m.task.a.preloadWifi)
	ui.OnCleanup(b.drop)
	return b
}
func (b *episodeBuffer) takeVOD(a *app, c vodCursor) *preparedEpisode {
	if b == nil || b.target != c.index || a.preloadWifi == nil || !a.preloadWifi.Peek() {
		return nil
	}
	p := b.staged.Peek()
	if p == nil || p.client != a.api || p.vod == nil || p.vod.cursor != c || p.media != p.vod.video.media || !p.canContinueVOD(time.Now()) {
		return nil
	}
	b.staged.Set(nil)
	b.drop()
	if p.stop != nil {
		p.stop()
		p.stop = nil
	}
	return p
}

// Once the user selects the episode, the foreground player can finish
// loading the same document instead of opening a second stream.
func (p *preparedEpisode) canContinueVOD(now time.Time) bool {
	if p.player == nil || p.state.Playing || p.state.Ended || p.state.Error != "" || !now.Before(p.expires) {
		return false
	}
	if p.state.Ready {
		return p.state.Duration > 0
	}
	return now.Before(p.readyBy)
}
func (s *vodStage) activate(st tvbox.State, auto bool) *vodRecovery {
	r := s.session
	// Attach normal failover candidates without resolving the first URL twice.
	c := s.cursor
	full := newVODRecovery(st, c.film, c.line().Flag, c.episode(), auto)
	full.lines = full.lines[1:]
	full.resolver, full.seen, full.current, full.preferred, full.share = r.resolver, r.seen, r.current, r.preferred, r.share
	return full
}
