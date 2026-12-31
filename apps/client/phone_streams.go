package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

var hlsResolution = regexp.MustCompile(`^[0-9]+[xX]([0-9]+)$`)

// CODECS and display names may contain commas and text resembling track
// references. Only complete attributes outside quotes describe the variant.
func hlsAttributes(raw string) map[string]string {
	attrs := make(map[string]string)
	start, quoted := 0, false
	for i := 0; i <= len(raw); i++ {
		if i < len(raw) {
			if raw[i] == '"' {
				quoted = !quoted
			}
			if quoted || raw[i] != ',' {
				continue
			}
		}
		key, value, ok := strings.Cut(raw[start:i], "=")
		key = strings.ToUpper(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		if _, duplicate := attrs[key]; !ok || quoted || duplicate || key == "" || value == "" {
			return nil
		}
		if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
			value = value[1 : len(value)-1]
		}
		attrs[key] = value
		start = i + 1
	}
	return attrs
}

// A group is self-contained only when every declared audio track is
// multiplexed into the video. Missing groups stay on the master playlist.
type hlsAudioGroups map[string]bool

func (groups hlsAudioGroups) add(raw string) {
	attrs := hlsAttributes(raw)
	id := attrs["GROUP-ID"]
	if id == "" || !strings.EqualFold(attrs["TYPE"], "AUDIO") {
		return
	}
	_, external := attrs["URI"]
	embedded, seen := groups[id]
	groups[id] = !external && (!seen || embedded)
}

func hlsVariant(raw string) (label, audio string, valid bool) {
	if raw == "" {
		return "", "", false
	}
	attrs := hlsAttributes(raw)
	_, video := attrs["VIDEO"]
	_, subtitles := attrs["SUBTITLES"]
	audio, hasAudio := attrs["AUDIO"]
	if attrs == nil || video || subtitles || hasAudio && audio == "" {
		return "", "", false
	}
	if m := hlsResolution.FindStringSubmatch(attrs["RESOLUTION"]); m != nil {
		label = m[1] + "p"
	}
	if rate, err := strconv.ParseUint(attrs["BANDWIDTH"], 10, 64); err == nil && rate > 0 {
		label = strings.TrimSpace(fmt.Sprintf("%s %d kbps", label, rate/1000))
	}
	return label, audio, true
}

const hlsBOM = "\ufeff"

// Some providers pad the tag separator. Only trim around the first colon
// in a declaration, never inside attributes or signed media URLs.
func normalizeHLSTag(line string) string {
	if !strings.HasPrefix(line, "#EXT") {
		return line
	}
	tag, value, ok := strings.Cut(line, ":")
	if !ok {
		return line
	}
	name, body := strings.TrimRight(tag, " \t"), strings.TrimLeft(value, " \t")
	if len(name) == len(tag) && len(body) == len(value) {
		return line
	}
	return name + ":" + body
}

func hasPlaylistHeader(head []byte) bool {
	head = bytes.TrimPrefix(bytes.TrimSpace(head), []byte(hlsBOM))
	line, _, _ := bytes.Cut(head, []byte("\n"))
	return bytes.Equal(bytes.TrimSpace(line), []byte("#EXTM3U"))
}

// Resolve relative paths at the final playlist URL, never at the site origin.
// Variants with separate audio, video or subtitles must stay on the master playlist.
func phoneVariants(base *url.URL, text string) (variants []streamQuality, first string) {
	return parsePhoneVariants(base, text, false)
}

// A variant emitted by the local relay uses the exact same endpoint as
// its master. A sync flag means this track must stay on the master.
func relayVariant(master, line string, u *url.URL) bool {
	root, _, _ := strings.Cut(line, "?")
	if root != master || line != u.String() || u.Fragment != "" {
		return false
	}
	q, err := url.ParseQuery(u.RawQuery)
	return err == nil && len(q) == 3 &&
		len(q["u"]) == 1 && q.Get("u") != "" &&
		len(q["tag"]) == 1 && q.Get("tag") != "" &&
		len(q["playlist"]) == 1 && q.Get("playlist") == "1"
}

func parsePhoneVariants(base *url.URL, text string, relay bool) (variants []streamQuality, first string) {
	text = strings.TrimPrefix(strings.TrimSpace(text), hlsBOM)
	header, text, _ := strings.Cut(text, "\n")
	if strings.TrimSpace(header) != "#EXTM3U" {
		return
	}
	groups := hlsAudioGroups{}
	if strings.Contains(text, "#EXT-X-MEDIA") {
		for row := range strings.SplitSeq(text, "\n") {
			if raw, ok := strings.CutPrefix(normalizeHLSTag(strings.TrimSpace(row)), "#EXT-X-MEDIA:"); ok {
				groups.add(raw)
			}
		}
	}
	var attrs string
	seen := map[string]bool{}
	for row := range strings.SplitSeq(text, "\n") {
		line := normalizeHLSTag(strings.TrimSpace(row))
		if after, ok := strings.CutPrefix(line, "#EXT-X-STREAM-INF:"); ok {
			attrs = after
			continue
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		raw := attrs
		attrs = ""
		u, err := base.Parse(line)
		if err != nil || u.Hostname() == "" || u.User != nil || seen[u.String()] {
			continue
		}
		if relay {
			if !relayVariant(base.String(), line, u) {
				continue
			}
		} else if u.Scheme != "https" {
			continue
		}
		if first == "" {
			first = u.String()
		}
		label, audio, valid := hlsVariant(raw)
		if !valid || label == "" || audio != "" && !groups[audio] {
			continue
		}
		seen[u.String()] = true
		variants = append(variants, streamQuality{Name: label, URL: u.String()})
		if len(variants) >= 24 {
			break
		}
	}
	return
}
func isPlaylist(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && strings.HasSuffix(strings.ToLower(u.Path), ".m3u8")
}

func readVariants(ctx context.Context, fetch movieFetch, raw string) ([]streamQuality, string, error) {
	resp, err := fetch(ctx, raw)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, "", errors.New("播放清单不可用")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20+1))
	if err != nil || len(b) > 1<<20 {
		return nil, "", errors.New("播放清单过大或无法读取")
	}
	base, _ := url.Parse(raw)
	if resp.Request != nil && resp.Request.URL != nil {
		base = resp.Request.URL
	}
	if base == nil {
		return nil, "", errors.New("播放清单地址无效")
	}
	relay := raw == base.String() && base.RawQuery == "" && registeredRelay(raw)
	variants, first := parsePhoneVariants(base, string(b), relay)
	if relay {
		rememberRelayVariants(raw, variants)
	}
	if first == "" {
		return nil, "", errors.New("播放清单为空")
	}
	return variants, first, nil
}
func isSiteHLSPlayback(raw, site string) bool {
	base := strings.TrimRight(site, "/")
	return base != "" && strings.HasPrefix(raw, base+"/api/proxy-m3u8?")
}

func (a *app) hlsPicker(master string, selected *ui.Signal[string]) {
	a.variantPicker(master, selected, false)
}

func (a *app) variantPicker(master string, selected *ui.Signal[string], publicOnly bool) {
	if publicOnly && (!isPlaylist(master) || !cmsMediaURL(master)) {
		return
	}
	if (!isPlaylist(master) && !isSiteHLSPlayback(master, a.api.base)) || mediaURLProblem(master, a.api.base) != "" {
		return
	}
	choices := ui.NewSignalFunc([]streamQuality(nil), nil)
	t := a.task()
	ui.Dynamic(func() {
		items := choices.Get()
		if len(items) == 0 {
			ui.Button("读取 HLS 画质").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				if t.busy.Peek() {
					return
				}
				t.busy.Set(true)
				ctx, cancel := context.WithTimeout(t.ctx, 10*time.Second)
				a.runRequest(ctx, cancel, func(ctx context.Context, c *apiClient) func() {
					original := relayMaster(master)
					fetch := (phoneMovie{}).fetcher(c)
					if publicOnly {
						client := newCMSHTTP()
						defer client.CloseIdleConnections()
						fetch = func(ctx context.Context, raw string) (*http.Response, error) {
							if raw != master {
								return nil, errCMS
							}
							req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
							if err != nil {
								return nil, err
							}
							return client.Do(req)
						}
					}
					items, _, err := readVariants(ctx, fetch, original)
					if original != master {
						for i := range items {
							if media, e := c.prepareMedia(ctx, items[i].URL, nil, true); e == nil {
								items[i].URL = media
							}
						}
					}
					return func() {
						t.busy.Set(false)
						if err != nil || len(items) == 0 {
							t.status.Set("没有可独立切换的画质，保持自动选择")
							return
						}
						t.status.Set("")
						choices.Set(append([]streamQuality{{Name: "自动", URL: master}}, items...))
					}
				})
			})
		} else {
			ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
				for _, q := range items {
					if mediaURLProblem(q.URL, a.api.base) == "" && (!publicOnly || cmsMediaURL(q.URL) && platformMediaURLProblem(q.URL, a.api.base) == "") {
						ui.Button(q.Name).Style(touchStyle).Disabled(func() bool { return selected.Get() == q.URL }).OnClick(func() { selected.Set(q.URL) })
					}
				}
			})
		}
	})
	t.feedback()
}

// Match the web's group test: read a short prefix of playable media, not
// just a successful response to the playlist. No site session goes upstream.
func liveSpeed(ctx context.Context, fetch movieFetch, raw string) string {
	start := time.Now()
	for depth := 0; depth <= 2; depth++ {
		resp, err := fetch(ctx, raw)
		if err != nil {
			return "不可用"
		}
		if resp.StatusCode != 200 && resp.StatusCode != 206 {
			resp.Body.Close()
			return "不可用"
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 128<<10))
		resp.Body.Close()
		if err != nil || len(body) == 0 {
			return "不可用"
		}
		if hasPlaylistHeader(body) {
			base, err := url.Parse(raw)
			if err != nil {
				return "不可用"
			}
			if resp.Request != nil && resp.Request.URL != nil {
				base = resp.Request.URL
			}
			if len(body) == 128<<10 && body[len(body)-1] != '\n' {
				body = body[:bytes.LastIndexByte(body, '\n')+1]
			}
			_, child := phoneVariants(base, string(body))
			if child == "" || child == raw {
				return "不可用"
			}
			raw = child
			continue
		}
		contentType := strings.ToLower(resp.Header.Get("Content-Type"))
		if isPlaylist(raw) || strings.Contains(contentType, "mpegurl") || strings.HasPrefix(contentType, "text/") || strings.Contains(contentType, "json") || bytes.HasPrefix(bytes.TrimSpace(body), []byte("<")) {
			return "不可用"
		}
		elapsed := max(time.Since(start), time.Microsecond)
		return fmt.Sprintf("%d ms · %d KB/s", elapsed.Milliseconds(), int64(float64(len(body))/1024/elapsed.Seconds()))
	}
	return "不可用"
}

func (a *app) liveSpeedControls(channels []liveItem, group, query *ui.Signal[string]) []*ui.Signal[string] {
	results := make([]*ui.Signal[string], len(channels))
	for i := range results {
		results[i] = ui.NewSignal("")
	}
	automatic := a.store.loadSettings().LiveSpeed
	test := ui.NewSignal(automatic)
	if automatic {
		ui.Watch(group.Get, func(string, string) { test.Set(true) })
	}
	ui.Button(func() string {
		if test.Get() {
			return "停止分组测速"
		}
		return "测速当前分组"
	}).Style(touchStyle).OnClick(func() {
		if !test.Peek() {
			for i, ch := range channels {
				if group.Peek() == "全部分组" || ch.Group == group.Peek() {
					results[i].Set("")
				}
			}
		}
		test.Set(!test.Peek())
	})
	active := ui.Current().WindowActive()
	ui.Dynamic(func() {
		if !test.Get() || !active.Get() {
			return
		}
		g := group.Get()
		q := strings.ToLower(strings.TrimSpace(query.Get()))
		ctx, stop := context.WithCancel(context.Background())
		ui.OnCleanup(stop)
		view := ui.Current()
		client := a.api
		var indices []int
		for i, ch := range channels {
			if ch.URL != "" && (g == "全部分组" || ch.Group == g) && strings.Contains(strings.ToLower(ch.Name+" "+ch.Group), q) && results[i].Peek() == "" {
				indices = append(indices, i)
			}
		}
		// Sequential work is canceled when leaving the list or starting playback.
		go func() {
			fetch := (phoneMovie{}).fetcher(client)
			for _, i := range indices {
				if ctx.Err() != nil {
					return
				}
				work, cancel := context.WithTimeout(ctx, 10*time.Second)
				label := liveSpeed(work, fetch, channels[i].URL)
				cancel()
				view.Post(func() {
					if ctx.Err() == nil && a.api == client {
						results[i].Set(label)
					}
				})
			}
			view.Post(func() {
				if ctx.Err() == nil {
					test.Set(false)
				}
			})
		}()
	})
	return results
}

func liveRecord(source, ch liveItem) (string, string, playRecord) {
	item := channelFavorite(source, ch)
	return item.Source, item.ID, playRecord{LiveOrigin: "live", Title: ch.Name, SourceName: source.Name, Cover: ch.Logo, Index: 1, TotalEpisodes: 1, SaveTime: time.Now().UnixMilli()}
}
func (a *app) rememberLive(source, ch liveItem) {
	if !a.store.loadSettings().SaveLive || !a.mobileConfig.Peek().CanWatchLive {
		return
	}
	key, id, record := liveRecord(source, ch)
	if !validChannelKey(key, id) {
		return
	}
	c := a.api
	write := c.queueHistoryMutation(func() error {
		if c.currentToken() == "" {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		return c.savePlayRecord(ctx, key, id, record)
	})
	go func() {
		if write() == nil {
			a.win.Update(func() {
				if a.api == c {
					a.historyRevision.Set(a.historyRevision.Peek() + 1)
				}
			})
		}
	}()
}
