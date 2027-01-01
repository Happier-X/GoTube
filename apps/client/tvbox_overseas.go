// Adapted from MyDouyin ce63a428cf4f app/tv_player.go. See internal/mytv/NOTICE.
package main

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Use the seekable relay for progressive files on both platforms. Preserve
// the Android playlist relay (including its ad settings) and selected variants.
func vodRelaySource(v *libraryPlayback, raw string, proxy bool) string {
	if raw == v.media && v.remote != "" {
		if proxy || progressiveVOD(v.remote) {
			raw = v.remote
		}
	}
	if !cmsMediaURL(raw) {
		return ""
	}
	if proxy || v.dpScope != nil || len(v.headers) > 0 || progressiveVOD(raw) {
		return raw
	}
	return ""
}

func filterVODAds(v *libraryPlayback, p settings) bool {
	return runtime.GOOS == "windows" && !v.live && !p.DisablePlaybackAdBlock
}

func needsVODHLSRelay(v *libraryPlayback, raw string, p settings) bool {
	return filterVODAds(v, p) && !dashManifest(raw) && (isPlaylist(raw) || strings.Contains(strings.ToLower(raw), ".m3u8"))
}

func vodPlaybackRelay(v *libraryPlayback, raw string, p settings) string {
	source := vodRelaySource(v, raw, vodProxyURL(p.VODProxy) != nil)
	adaptive := runtime.GOOS == "windows" && (isPlaylist(raw) || dashManifest(raw))
	if source == "" && (adaptive || needsVODHLSRelay(v, raw, p)) && cmsMediaURL(raw) {
		source = raw
	}
	return source
}

// A relay's random local URL is part of the staged player's media item.
// Its lifetime must outlive the lookup task and follow the prepared player.
func (p *preparedEpisode) stageSource(prefs settings) (string, error) {
	if p.vod == nil || runtime.GOOS != "windows" && runtime.GOOS != "android" {
		return p.media, nil
	}
	v := p.vod.video
	if v.live || v.private != nil || prefs.VODProxy != "" || platformMediaURLProblem(p.media, p.client.base) != "" {
		return "", errCMS
	}
	source := vodPlaybackRelay(v, p.media, prefs)
	if source == "" || runtime.GOOS == "android" && !progressiveVOD(source) {
		return p.media, nil
	}
	if platformMediaURLProblem(source, p.client.base) != "" {
		return "", errCMS
	}
	life, stop := context.WithCancel(context.Background())
	client := playbackHTTP("", true, false)
	closeRelay := func() { stop(); client.CloseIdleConnections() }
	local, err := openVODRelay(life, client, source, v.headers, filterVODAds(v, prefs))
	if err != nil {
		closeRelay()
		return "", err
	}
	p.relayURL, p.closeRelay = local, closeRelay
	return local, nil
}

func (a *app) playVODMedia(v *libraryPlayback, raw string, at int64, p settings, pick func(), chrome androidPlayback, save func(videoState)) {
	if prepared := chrome.prepared; prepared != nil && prepared.closeRelay != nil {
		if prepared.vod.video == v && prepared.media == raw && prepared.player != nil && at == 0 && p.VODProxy == "" {
			ui.OnCleanup(prepared.closeRelay)
			prepared.closeRelay = nil
			prepared.media = prepared.relayURL
			a.playResolvedMedia(prepared.media, at, p, false, pick, chrome, save)
			return
		}
		prepared.release()
	}
	filterHLS := needsVODHLSRelay(v, raw, p)
	// Keep the preloaded decoder when the URL and its transport still match.
	if prepared := chrome.prepared; !filterHLS && prepared != nil && prepared.media == raw && prepared.player != nil && vodProxyURL(p.VODProxy) == nil && len(v.headers) == 0 {
		a.playVideoWithSettings(raw, at, p, false, pick, chrome, save)
		return
	}
	source := vodPlaybackRelay(v, raw, p)
	if source != "" && platformMediaURLProblem(source, a.api.base) == "" {
		current := *v
		current.media = source
		a.playHeaderMediaAt(&current, p, chrome, at, pick, save)
		return
	}
	a.playVideoWithSettings(raw, at, p, false, pick, chrome, save)
}

type vod4K struct {
	task   mobileTask
	active *ui.Signal[*libraryPlayback]
	result *ui.Signal[*tvbox.MovyResult]
}

func (a *app) newVOD4K() *vod4K {
	return &vod4K{a.task(), ui.NewSignal[*libraryPlayback](nil), ui.NewSignal[*tvbox.MovyResult](nil)}
}
func (o *vod4K) playback(original *libraryPlayback, selected string, chrome androidPlayback) (*libraryPlayback, string, androidPlayback) {
	v := o.active.Get()
	if v == nil {
		return original, selected, chrome
	}
	chrome.prepared = nil
	chrome.recovery = &androidRecoveryHooks{warm: func() {}, quiet: func() {}, watch: func(time.Time) {}, fail: func(_ string, eligible bool) {
		if eligible && o.task.ctx.Err() == nil && o.active.Peek() == v {
			o.task.status.Set("海外源播放失败，已返回站内线路")
			o.active.Set(nil)
		}
	}}
	return v, v.media, chrome
}
func overseasQuery(c vodCursor) tvbox.OnlineSubQuery {
	q := c.lookup()
	title, _, year, series := c.film.lookupTitle()
	q.Title = title
	if len(year) == 4 && atoi(year) > 0 {
		q.Year = year
	}
	q.IsTV = q.IsTV || series
	if q.IsTV {
		if _, unique := matchingVODEpisode(c.episode(), c.line(), false); !unique {
			q.Title = ""
		}
	}
	if q.IsTV && (q.Episode < 1 || q.Season < 1 || c.episode().GeneratedName) || bonusEpisode(c.episode().Name) {
		q.Title = ""
	}
	return q
}
func overseasMedia(v tvbox.MovyStream, subs []tvbox.SubtitleTrack, base string) *libraryPlayback {
	if !cmsMediaURL(v.URL) || platformMediaURLProblem(v.URL, base) != "" {
		return nil
	}
	return &libraryPlayback{media: v.URL, headers: mergeHeaderMaps(nil, v.Headers), tracks: subtitleTracks(subs)}
}
func (o *vod4K) tools(m *vodManager, c vodCursor, cast *vodCast) {
	q := overseasQuery(c)
	if q.Title == "" {
		return
	}
	t := o.task
	open := ui.NewSignal(false)
	ui.Button("4K 海外源 / 节点").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(func() bool { return o.active.Get() != nil }, func() {
		ui.Button("返回站内线路").Style(touchStyle).OnClick(func() { o.active.Set(nil); t.status.Set("") })
	})
	t.feedback()
	ui.Show(open, func() {
		ui.Text("手动查询将向 every.film 或 Movy 发送片名、年份和集号。请选择有权观看的内容，清晰度以节点返回为准。").Style(mutedStyle)
		hint, _ := t.a.vodNav.discoverHint(c.film)
		fetch := func(node string) {
			if t.busy.Peek() {
				return
			}
			t.busy.Set(true)
			t.status.Set("")
			o.result.Set(nil)
			ctx, stop := context.WithTimeout(t.ctx, 40*time.Second)
			t.a.runRequest(ctx, stop, func(ctx context.Context, _ *apiClient) func() {
				reader := tvbox.NewLibraryReader(m.profile.http)
				id, imdb := 0, ""
				if hint.Source == "tmdb" && hint.IsTV == q.IsTV {
					id = atoi(hint.ID)
				}
				if id <= 0 {
					if meta, e := reader.LookupEveryfilm(ctx, q.Title, q.Year, q.IsTV); e == nil && meta != nil && (q.IsTV || meta.Year == "" || q.Year == "" || meta.Year == q.Year) {
						id = atoi(meta.TMDBID)
						imdb = meta.IMDbID
					}
				}
				var result *tvbox.MovyResult
				if id > 0 {
					result, _ = reader.FetchMovy4K(ctx, id, imdb, q.Title, q.Year, q.IsTV, node, max(1, q.Season), max(1, q.Episode))
				}
				return func() {
					if t.ctx.Err() != nil {
						return
					}
					t.busy.Set(false)
					if result == nil || len(result.Streams) == 0 {
						t.status.Set("未匹配可用资源，已保留当前播放")
						return
					}
					o.result.Set(result)
				}
			})
		}
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			ui.Button("自动匹配节点").Style(touchStyle).Disabled(t.busy).OnClick(func() { fetch("") })
			for _, node := range tvbox.MovyProviders() {
				ui.Button(node).Style(touchStyle).Disabled(t.busy).OnClick(func() { fetch(node) })
			}
		})
		ui.Dynamic(func() {
			r := o.result.Get()
			if r == nil {
				return
			}
			found := false
			for _, stream := range r.Streams {
				v := overseasMedia(stream, r.Subs, t.a.api.base)
				if v == nil {
					continue
				}
				found = true
				label := strings.TrimSpace(firstNonempty(stream.Provider, r.Provider) + " · " + firstNonempty(stream.Quality, fmt.Sprintf("%dp", stream.Height)))
				ui.Button("播放 · " + label).Style(touchStyle).OnClick(func() {
					if cast.target.Peek().ControlURL != "" {
						t.status.Set("请先结束投屏")
						return
					}
					o.active.Set(v)
					t.status.Set("正在使用海外源 · " + label)
				})
			}
			if !found {
				ui.Text("节点未返回可用的 HTTPS 视频").Style(mutedStyle)
			}
		})
	})
}
