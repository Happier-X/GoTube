package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/mobile"
)

type streamQuality struct{ Name, URL string }
type skipConfig struct {
	Enable bool    `json:"enable"`
	Intro  float64 `json:"intro_time"`
	Outro  float64 `json:"outro_time"`
}

func (c *apiClient) resolveTVBoxEpisode(ctx context.Context, d *searchResult, index int) error {
	if !hasPlaybackEpisode(*d, index) {
		return nil
	}
	if len(d.spiderEpisodes) > 0 {
		return c.resolvePhoneSpider(ctx, d, index)
	}
	raw := d.Episodes[index]
	u, err := url.Parse(raw)
	if err != nil || (u.Path != "/api/tvbox/play" && u.Path != "/api/source-script/play") {
		return c.ensureDirectMediaURL(ctx, d, index)
	}
	site, err := url.Parse(c.base)
	if err != nil {
		return err
	}
	u = site.ResolveReference(u)
	if u.Scheme != site.Scheme || !strings.EqualFold(u.Host, site.Host) || u.User != nil {
		return errors.New("片源解析地址与站点不一致")
	}
	q := u.Query()
	if d.Source == "" || q.Get("key") != "tvbox:"+d.Source || q.Get("sourceId") != d.ID || d.ID == "" || q.Get("episodeIndex") != strconv.Itoa(index) {
		return errors.New("TVBox 分集与当前片源不匹配")
	}
	q.Set("format", "json")
	if c.playbackSettings != nil {
		q.Set("adblock", c.playbackAdBlock())
		q.Set("source", d.Source)
	}
	out, err := requestJSON[struct {
		URL         string
		PlaybackURL string
		Qualities   []streamQuality
	}](ctx, c, "/api/tvbox/play?"+q.Encode())
	if err != nil {
		return err
	}
	if out.PlaybackURL != "" && c.siteHLSPlaybackURL(out.PlaybackURL) != "" {
		// Site HLS proxy handles ad blocking on its own.
		if !isAllowedPlaybackURL(out.URL) && !validHTTPURL(out.URL) {
			return errors.New("解析地址不可用")
		}
	} else {
		wrapped, err := c.preparePlayableMedia(ctx, out.URL, nil)
		if err != nil || wrapped == "" {
			return errors.New("解析地址不可用")
		}
		out.URL = wrapped
	}
	d.Episodes[index] = out.URL
	if out.PlaybackURL != "" {
		d.PlaybackURLs = make([]string, len(d.Episodes))
		d.PlaybackURLs[index] = out.PlaybackURL
	}
	for _, v := range out.Qualities {
		if v.Name != "" && isAllowedPlaybackURL(v.URL) {
			d.qualities = append(d.qualities, v)
		}
	}
	return nil
}

type skipLookup struct {
	ready  chan struct{}
	config *skipConfig
	until  time.Time
}

// Media preparation can proceed while the skip request is in flight. A nil
// config after completion means use local preferences, including on timeout.
type playbackSkip struct {
	ready  bool
	config *skipConfig
}

func (h *androidRecoveryHooks) onSkipReady(apply func(*skipConfig)) {
	ui.Effect(func() {
		if result := h.skip.Get(); result.ready {
			apply(result.config)
		}
	})
}

func (r *androidRecoverySession) stopSkip() {
	if r.cancelSkip != nil {
		r.cancelSkip()
		r.cancelSkip = nil
	}
	r.skip = nil
}

func (r *androidRecoverySession) prepareSkip(item searchResult) {
	r.stopSkip()
	if !r.loadSkip || item.short || item.Source == shortDramaSource || item.ID == "" || !r.client.inPlaybackScope(item.Source, r.special) {
		return
	}
	// The address lookup is cancelled when a player is mounted. This
	// request must survive that transition, but not a source or route change.
	ctx, cancel := context.WithCancel(r.page)
	pending := ui.NewSignal(playbackSkip{})
	r.skip, r.cancelSkip = pending, cancel
	r.request(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
		config := c.videoSkip(ctx, item.Source, item.ID)
		return func() {
			if r.skip == pending && r.page.Err() == nil {
				pending.Set(playbackSkip{ready: true, config: config})
			}
		}
	})
}

func (c *apiClient) rememberSkip(source, id string, cfg *skipConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.skipLookups == nil {
		c.skipLookups = make(map[string]*skipLookup)
	}
	c.skipLookups[detailPath(source, id)] = &skipLookup{config: cfg, until: time.Now().Add(time.Minute)}
}

// A cached nil is a successful “no custom skip” response. Share the detail
// screen's pending read with playback and never cache a network failure.
func (c *apiClient) videoSkip(ctx context.Context, source, id string) *skipConfig {
	ctx, stop := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer stop()
	key := detailPath(source, id)
	for {
		c.mu.Lock()
		if c.skipLookups == nil {
			c.skipLookups = make(map[string]*skipLookup)
		}
		if entry := c.skipLookups[key]; entry != nil {
			if wait := entry.ready; wait != nil {
				c.mu.Unlock()
				select {
				case <-wait:
					continue
				case <-ctx.Done():
					return nil
				}
			}
			if time.Now().Before(entry.until) {
				c.mu.Unlock()
				return entry.config
			}
		}
		if len(c.skipLookups) >= 32 {
			for k, v := range c.skipLookups {
				if v.ready == nil {
					delete(c.skipLookups, k)
					break
				}
			}
		}
		entry := &skipLookup{ready: make(chan struct{})}
		c.skipLookups[key] = entry
		c.mu.Unlock()
		out, err := requestJSON[*skipConfig](ctx, c, "/api/skipconfigs?"+url.Values{"source": {source}, "id": {id}}.Encode())
		c.mu.Lock()
		close(entry.ready)
		entry.ready = nil
		if current := c.skipLookups[key]; current != entry {
			if current != nil {
				out = current.config
			}
		} else if err != nil {
			delete(c.skipLookups, key)
			out = nil
		} else {
			entry.config = out
			entry.until = time.Now().Add(time.Minute)
		}
		c.mu.Unlock()
		return out
	}
}

func applyVideoSkip(p settings, conf *skipConfig) settings {
	if conf == nil {
		return p
	}
	p.IntroSeconds, p.OutroSeconds = 0, 0
	if conf.Enable {
		if conf.Intro >= 0 && conf.Intro <= 3600 {
			p.IntroSeconds = int64(conf.Intro)
		}
		if conf.Outro <= 0 && conf.Outro >= -3600 {
			p.OutroSeconds = int64(-conf.Outro)
		}
	}
	return p
}

func (a *app) skipPanel(d *searchResult, prefs settings, buffer *episodeBuffer) {
	if strings.Contains(d.Source+d.ID, "+") {
		return
	}
	client := a.api
	open := ui.NewSignal(false)
	ui.Button("片头片尾").Style(touchStyle).OnClick(func() { open.Set(true) })
	mobile.Sheet(open, mobile.SheetOptions{Label: "跳过片头片尾", Detents: []float32{.72}}, func() {
		t := a.task()
		head, tail := ui.NewSignal(strconv.FormatInt(prefs.IntroSeconds, 10)), ui.NewSignal(strconv.FormatInt(prefs.OutroSeconds, 10))
		ui.ScrollView().Style(scrollBodyStyle).Children(func() {
			ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(10)).Children(func() {
				ui.Text(d.Title + " · " + searchSource(*d)).Style(titleStyle)
				ui.Text("保存到当前账号，仅此片源生效。下次播放时应用，填 0 关闭。").Style(mutedStyle)
				ui.Text("片头秒数")
				ui.TextInput(head).Style(s.Width(s.Fill), s.MinHeight(44))
				ui.Text("片尾秒数")
				ui.TextInput(tail).Style(s.Width(s.Fill), s.MinHeight(44))
				ui.Button("保存").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
					i, ie := strconv.Atoi(head.Peek())
					o, oe := strconv.Atoi(tail.Peek())
					if ie != nil || oe != nil || min(i, o) < 0 || max(i, o) > 3600 {
						t.status.Set("请输入 0 至 3600 的整数")
						return
					}
					cfg := skipConfig{i+o > 0, float64(i), -float64(o)}
					t.send("POST", "/api/skipconfigs", map[string]any{"key": d.Source + "+" + d.ID, "config": cfg}, "已保存", func() {
						client.rememberSkip(d.Source, d.ID, &cfg)
						prefs = applyVideoSkip(prefs, &cfg)
						if buffer != nil {
							buffer.current.skip = &cfg
						}
					})
				})
				t.feedback()
			})
		})
	})
}

type timedComment struct {
	Second int
	Text   string
}

func commentsAt(items []timedComment, second int) string {
	i, _ := slices.BinarySearchFunc(items, second-2, func(v timedComment, n int) int { return v.Second - n })
	lines := []string{}
	for ; i < len(items) && len(lines) < 3 && items[i].Second <= second; i++ {
		lines = append(lines, items[i].Text)
	}
	return strings.Join(lines, "\n")
}

func (c *apiClient) comments(ctx context.Context, title string, index int) (commentBatch, error) {
	data, err := c.do(ctx, "POST", "/api/danmaku/match", map[string]string{"fileName": fmt.Sprintf("%s 第%d集", title, index+1)})
	if err != nil {
		return commentBatch{}, err
	}
	var matches struct{ Matches []struct{ EpisodeID int } }
	if json.Unmarshal(data, &matches) != nil || len(matches.Matches) == 0 || matches.Matches[0].EpisodeID <= 0 {
		return commentBatch{}, errors.New("没有匹配的弹幕")
	}
	return c.episodeComments(ctx, matches.Matches[0].EpisodeID)
}
func (c *apiClient) episodeComments(ctx context.Context, id int) (commentBatch, error) {
	out, err := requestJSON[struct{ Comments []struct{ P, M string } }](ctx, c, "/api/danmaku/comment?episodeId="+strconv.Itoa(id))
	if err != nil {
		return commentBatch{}, err
	}
	var items []timedComment
	for _, v := range out.Comments {
		raw, _, _ := strings.Cut(v.P, ",")
		n, err := strconv.ParseFloat(raw, 64)
		if err == nil && n >= 0 && n < 86400 && v.M != "" {
			items = append(items, timedComment{int(n), truncateRunes(strings.Join(strings.Fields(v.M), " "), 60)})
		}
	}
	slices.SortStableFunc(items, func(a, b timedComment) int { return a.Second - b.Second })
	if len(items) == 0 {
		return commentBatch{}, errors.New("当前分集暂无弹幕")
	}
	config, _ := requestJSON[commentConfig](ctx, c, commentFilterPath)
	return commentBatch{items, config.Rules}, nil
}

func (a *app) commentButton(d *searchResult, index int, track *commentTrack) {
	t := a.task()
	ui.Button(func() string {
		if track.autoLoading.Get() {
			return "正在加载弹幕…"
		}
		if len(track.raw.Get()) > 0 {
			return "关闭弹幕"
		}
		return "加载弹幕"
	}).Style(touchStyle).Disabled(func() bool { return t.busy.Get() || track.autoLoading.Get() }).OnClick(func() {
		track.manual = true
		if len(track.raw.Peek()) > 0 {
			track.load(commentBatch{items: []timedComment{}})
			return
		}
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 18*time.Second)
		a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
			items, err := c.comments(ctx, d.Title, index)
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set(humanError(err))
					return
				}
				track.load(items)
			}
		})
	})
	t.feedback()
}
