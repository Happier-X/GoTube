package main

import (
	"context"
	"html"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type subtitleCue struct {
	start, end int64
	text       string
	style      subtitleStyle
	runs       *[]assRun
	maxEnd     int64
}

var subtitleTags = regexp.MustCompile(`<[^>\n]*>|\{\\[^}\n]*\}`)

func subtitleTime(raw string) int64 {
	parts := strings.Split(strings.ReplaceAll(raw, ",", "."), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return -1
	}
	var ms int64
	for i, part := range parts {
		n, err := strconv.ParseFloat(part, 64)
		if err != nil || !(n >= 0 && n < 60) || i+1 < len(parts) && n != float64(int64(n)) {
			return -1
		}
		ms = ms*60 + int64(n*1000+.5)
	}
	return ms
}

func parseSubtitles(raw string) []subtitleCue {
	if len(raw) > tvbox.MaxSubtitleBytes || !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return nil
	}
	lines := strings.Split(strings.ReplaceAll(strings.TrimPrefix(raw, "\ufeff"), "\r", ""), "\n")
	var out []subtitleCue
	var ass assReader
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		var start, end, text string
		if ass.header(line) {
			continue
		}
		var style subtitleStyle
		var runs *[]assRun
		if row, ok := strings.CutPrefix(line, "Dialogue:"); ok {
			start, end, text, style, runs = ass.dialogue(row)
		} else if l, r, ok := strings.Cut(line, "-->"); ok {
			fields := strings.Fields(r)
			if len(fields) == 0 {
				continue
			}
			start, end = strings.TrimSpace(l), fields[0]
			from := i + 1
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				i++
			}
			text = html.UnescapeString(subtitleTags.ReplaceAllString(strings.Join(lines[from:i+1], "\n"), ""))
		} else {
			continue
		}
		a, b := subtitleTime(start), subtitleTime(end)
		text = strings.TrimSpace(text)
		if a >= 0 && b > a && text != "" {
			out = append(out, subtitleCue{start: a, end: b, text: truncateRunes(text, 300), style: style, runs: runs})
			if len(out) >= 20000 {
				break
			}
		}
	}
	slices.SortStableFunc(out, func(a, b subtitleCue) int { return int(a.start - b.start) })
	var longest int64
	for i := range out {
		longest = max(longest, out[i].end)
		out[i].maxEnd = longest
	}
	return out
}

func subtitleAt(cues []subtitleCue, ms int64) string {
	var lines []string
	for _, c := range currentCues(cues, ms) {
		if c.text != "" {
			lines = append(lines, c.text)
		}
	}
	return strings.Join(lines, "\n")
}

type tvSubtitle struct{ label, url string }

func subtitleTracks(tracks []tvbox.SubtitleTrack) []tvSubtitle {
	var out []tvSubtitle
	preferred := false
	seen := map[string]bool{}
	for _, track := range tracks {
		if seen[track.URL] || len(track.URL) > 8192 || !cmsMediaURL(track.URL) {
			continue
		}
		name := normalizeSearchQuery(track.Name)
		if name == "" {
			name = normalizeSearchQuery(track.Lang)
		}
		if name == "" {
			name = strconv.Itoa(len(out) + 1)
		}
		out = append(out, tvSubtitle{truncateRunes(name, 24), track.URL})
		lang := strings.ToLower(strings.TrimSpace(track.Lang))
		if !preferred && (lang == "zh" || strings.HasPrefix(lang, "zh-") || strings.HasPrefix(lang, "zh_") || lang == "chi" || lang == "zho" || strings.Contains(name, "中文") || strings.Contains(name, "简体") || strings.Contains(name, "繁體") || strings.Contains(name, "繁体")) {
			last := out[len(out)-1]
			copy(out[1:], out)
			out[0] = last
			preferred = true
		}
		seen[track.URL] = true
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func autoVODSubtitles(c androidPlayback, tracks []tvSubtitle, mkv bool) {
	key := c.recorder.subtitleChoice()
	if key == "off" || (mkv && strings.HasPrefix(key, "embed:")) {
		return
	}
	if len(tracks) == 0 || c.subtitles == nil || c.subtitles.Peek() != nil {
		return
	}
	view := ui.Current()
	life, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	started := false
	start := func() {
		if started || life.Err() != nil || c.subtitles.Peek() != nil {
			return
		}
		started = true
		ctx, cancel := context.WithTimeout(life, 8*time.Second)
		go func(track tvSubtitle) {
			client := newCMSHTTP()
			defer client.CloseIdleConnections()
			rows := readTVSubtitles(ctx, client, track)
			view.Post(func() {
				defer cancel()
				applyAutoSubtitle(ctx, c, rows)
			})
		}(tracks[max(0, preferredTrack(strings.TrimPrefix(key, "source:"), tracks, func(t tvSubtitle) string { return t.label }))])
	}
	// Wait for Media3 to restore a saved choice before falling back to a
	// source subtitle. An explicit selection sets a non-nil cue slice.
	if !mkv && c.textMenu != nil && strings.HasPrefix(key, "media3:") {
		ui.Watch(func() bool { return c.textMenu.Get() != nil }, func(ready, _ bool) {
			if ready {
				start()
			}
		})
		return
	}
	start()
}

func applyAutoSubtitle(ctx context.Context, c androidPlayback, rows []subtitleCue) {
	// A non-nil empty slice records an explicit choice to disable subtitles.
	if ctx.Err() == nil && c.subtitles.Peek() == nil && len(rows) > 0 {
		c.subtitles.Set(rows)
	}
}

func readTVSubtitles(ctx context.Context, client *http.Client, track tvSubtitle) []subtitleCue {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, track.url, nil)
	if err != nil || !cmsMediaURL(track.url) {
		return nil
	}
	if req.URL.Host == "subf2m.co" {
		req.Header.Set("User-Agent", tvbox.DefaultUserAgent)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, tvbox.MaxSubtitleBytes+1))
	if err != nil || len(raw) > tvbox.MaxSubtitleBytes {
		return nil
	}
	// Keep ASS runs for the phone overlay without passing network scripts
	// to the native renderer. Windows reads the same cues as plain text.
	text, name := tvbox.DecodeSubtitle(raw, track.url)
	if advancedScript(text) != "" {
		return parseSubtitles(text)
	}
	var out []subtitleCue
	var longest int64
	for _, cue := range tvbox.ParseDecodedSubtitle(text, name) {
		a, b := cue.Start.Milliseconds(), cue.End.Milliseconds()
		if a < 0 || b <= a || cue.Text == "" {
			continue
		}
		longest = max(longest, b)
		out = append(out, subtitleCue{start: a, end: b, text: truncateRunes(cue.Text, 300), maxEnd: longest})
		if len(out) >= 20000 {
			break
		}
	}
	return out
}

type subLookupTransport struct{ next http.RoundTripper }

// Download links may redirect to a public HTTPS file. Only the fresh,
// credential-free CMS client used for online results follows these links.
func subtitleDownloadRedirect(req *http.Request, via []*http.Request) error {
	if len(via) > 3 || req.Method != http.MethodGet || !cmsMediaURL(req.URL.String()) {
		return http.ErrUseLastResponse
	}
	req.Header.Del("Referer")
	return nil
}

func (t subLookupTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.User != nil || (r.URL.Host != "every.film" && r.URL.Host != "subf2m.co") {
		return nil, errCMS
	}
	return t.next.RoundTrip(r)
}
func (t subLookupTransport) CloseIdleConnections() {
	if tr, ok := t.next.(interface{ CloseIdleConnections() }); ok {
		tr.CloseIdleConnections()
	}
}

func pickDesktopSubtitle() ([]byte, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Title: "选择字幕", Filters: []mygo.FileFilter{{Name: "字幕", Extensions: []string{"srt", "vtt", "ass", "ssa", "zip"}}}})
	if err != nil || len(paths) != 1 {
		return nil, err
	}
	if !localDriveRoot(paths[0]) {
		return nil, errCMS
	}
	f, err := os.Open(paths[0])
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, tvbox.MaxSubtitleBytes+1))
}

func localSubtitle(data []byte) ([]subtitleCue, string) {
	text, _ := tvbox.DecodeSubtitle(data, "")
	return parseSubtitles(text), advancedScript(text)
}

func formatPlaybackSubtitles(rows []subtitleCue, delay int64, format string) string {
	cues := make([]tvbox.SubtitleCue, 0, len(rows))
	for _, row := range rows {
		cues = append(cues, tvbox.SubtitleCue{
			Start: time.Duration(max(0, row.start+delay)) * time.Millisecond,
			End:   time.Duration(row.end+delay) * time.Millisecond,
			Text:  row.text,
		})
	}
	return tvbox.FormatSubtitle(cues, format)
}

func (t mobileTask) subtitleCopyTools(cues *ui.Signal[[]subtitleCue], delay *ui.Signal[int64]) {
	open := ui.NewSignal(false)
	ui.Button("转换字幕").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
			for _, format := range []string{"SRT", "VTT", "TXT"} {
				ui.Button("复制 " + format).Style(touchStyle).Disabled(t.busy).OnClick(func() {
					rows, offset := cues.Peek(), delay.Peek()
					t.busy.Set(true)
					ctx, cancel := context.WithCancel(t.ctx)
					t.a.runRequest(ctx, cancel, func(context.Context, *apiClient) func() {
						text := formatPlaybackSubtitles(rows, offset, format)
						return func() {
							t.busy.Set(false)
							if !sameCues(rows, cues.Peek()) || offset != delay.Peek() {
								return
							}
							switch {
							case text == "":
								t.status.Set("当前偏移下没有可复制的字幕")
							case runtime.GOOS == "android" && len(text) > 384<<10:
								t.status.Set("字幕过长，无法复制到系统剪贴板")
							default:
								mygo.Clipboard.WriteText(text)
								t.status.Set("已复制 " + format + " 字幕")
							}
						}
					})
				})
			}
		})
	})
}

func subtitleQuery(q tvbox.OnlineSubQuery, title, season, episode string) (tvbox.OnlineSubQuery, bool) {
	name := watchText(title)
	if name == "" || strings.ContainsAny(title, `/\`) {
		return tvbox.OnlineSubQuery{}, false
	}
	if name != q.Title {
		q.Title = name
		q.Year = ""
		q.TMDBID = ""
		q.IMDbID = ""
	}
	if q.IsTV {
		q.Season = atoi(strings.TrimSpace(season))
		q.Episode = atoi(strings.TrimSpace(episode))
		if q.Season < 1 || q.Season > 999 || q.Episode < 1 || q.Episode > 99999 {
			return tvbox.OnlineSubQuery{}, false
		}
	} else {
		q.Season, q.Episode = 0, 0
	}
	return q, true
}

func playbackSubtitleQuery(detail *searchResult, index int) tvbox.OnlineSubQuery {
	q := tvbox.OnlineSubQuery{Title: watchText(detail.Title)}
	if len(detail.Year) == 4 && atoi(detail.Year) > 0 {
		q.Year = detail.Year
	}
	_, season, _ := tvbox.ParseVodTitle(q.Title)
	q.IsTV = len(detail.Episodes) > 1 || season > 0 || numberedEpisode(rawEpisode(detail, index)) != ""
	if q.IsTV {
		q.Season = max(1, season)
		for ref, slot := range providerEpisodeSlots(detail) {
			if slot == index && slot >= 0 {
				q.Episode = ref.number
				if ref.season > 0 {
					q.Season = ref.season
				}
				break
			}
		}
	}
	return q
}

func (a *app) projectionTools(cues *ui.Signal[[]subtitleCue], delay *ui.Signal[int64], render *phoneRender, detail *searchResult, index int) {
	var query tvbox.OnlineSubQuery
	// Library, drive and direct links get a blank form. Do not suggest a
	// private filename, path or stream address as a public search term.
	allow := !detail.live && !detail.short
	if allow && detail.Title != "" && a.api.inPlaybackScope(detail.Source, false) {
		query = playbackSubtitleQuery(detail, index)
	}
	a.subtitlePanel(cues, delay, render, detail.tvSubtitles, query, allow, nil)
}

func (a *app) subtitleTools(cues *ui.Signal[[]subtitleCue], delay *ui.Signal[int64], render *phoneRender, tracks []tvSubtitle, lookup tvbox.OnlineSubQuery) {
	a.subtitlePanel(cues, delay, render, tracks, lookup, true, nil)
}

func (a *app) subtitlePanel(cues *ui.Signal[[]subtitleCue], delay *ui.Signal[int64], render *phoneRender, tracks []tvSubtitle, lookup tvbox.OnlineSubQuery, allowSearch bool, rec *vodRecorder) {
	t := a.task()
	run := func(method string) {
		t.busy.Set(true)
		t.status.Set("")
		ctx, cancel := context.WithTimeout(t.ctx, 3*time.Minute)
		a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
			var raw []byte
			var dst any
			if method == "pickSubtitle" {
				dst = &raw
			}
			var err error
			if runtime.GOOS == "windows" && method == "pickSubtitle" {
				raw, err = pickDesktopSubtitle()
			} else {
				err = mygo.Native(moonAndroidPlugin).Call(ctx, method, nil, dst)
			}
			parsed, script := localSubtitle(raw)
			return func() {
				t.busy.Set(false)
				if err != nil {
					t.status.Set("系统功能不可用或文件读取失败")
					return
				}
				if method != "pickSubtitle" || len(raw) == 0 {
					return
				}
				if len(parsed) == 0 && (script == "" || render == nil) {
					t.status.Set("请选择 2 MiB 内的 SRT、VTT、ASS、SSA 字幕或 ZIP，支持 UTF-8、带 BOM 的 UTF-16 和 GB18030")
					return
				}
				delay.Set(0)
				render.setSubtitle(script)
				cues.Set(append([]subtitleCue{}, parsed...))
				rec.rememberSubtitle("")
			}
		})
	}
	ui.Button("本地字幕").Style(touchStyle).Disabled(t.busy).OnClick(func() { run("pickSubtitle") })
	showTrack := func(track tvSubtitle, online bool) {
		prefix := "片源字幕 · "
		if online {
			prefix = "在线 · "
		}
		ui.Button(prefix + track.label).Style(touchStyle).Disabled(t.busy).OnClick(func() {
			t.busy.Set(true)
			t.status.Set("")
			ctx, cancel := context.WithTimeout(t.ctx, 8*time.Second)
			a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
				client := newCMSHTTP()
				if online {
					client.CheckRedirect = subtitleDownloadRedirect
				}
				defer client.CloseIdleConnections()
				parsed := readTVSubtitles(ctx, client, track)
				return func() {
					t.busy.Set(false)
					if len(parsed) == 0 {
						t.status.Set("无法读取字幕")
						return
					}
					delay.Set(0)
					render.setSubtitle("")
					cues.Set(parsed)
					if online {
						rec.rememberSubtitle("")
					} else {
						rec.rememberSubtitle("source:" + trackKey(track.label))
					}
					t.status.Set("已加载" + prefix + track.label)
				}
			})
		})
	}
	for _, track := range tracks {
		showTrack(track, false)
	}
	if allowSearch {
		online := ui.NewSignalFunc([]tvSubtitle(nil), nil)
		name := ui.NewSignal(lookup.Title)
		series := ui.NewSignal(lookup.IsTV)
		initialEpisode := ""
		if lookup.Episode > 0 {
			initialEpisode = strconv.Itoa(lookup.Episode)
		}
		season, episode := ui.NewSignal(strconv.Itoa(max(1, lookup.Season))), ui.NewSignal(initialEpisode)
		ui.Button("在线字幕").Style(touchStyle).Disabled(t.busy).OnClick(func() {
			if online.Peek() != nil {
				online.Set(nil)
				t.status.Set("")
				return
			}
			t.status.Set("确认后将使用片名在 every.film 和 subf2m.co 查询字幕")
			online.Set([]tvSubtitle{})
		})
		ui.Dynamic(func() {
			results := online.Get()
			if results == nil {
				return
			}
			if len(results) > 0 {
				for _, track := range results {
					showTrack(track, true)
				}
				ui.Button("修改搜索").Style(touchStyle).Disabled(t.busy).OnClick(func() { online.Set([]tvSubtitle{}); t.status.Set("") })
				return
			}
			ui.TextInput(name).ReadOnly(t.busy).Label("字幕搜索片名").Style(s.Width(s.Fill))
			ui.Checkbox(series, "按季集搜索").Disabled(t.busy)
			ui.Show(series, func() {
				ui.Row().Style(rowStyle).Children(func() {
					ui.TextInput(season).ReadOnly(t.busy).Label("季号").Style(s.Grow(1), s.MinWidth(0))
					ui.TextInput(episode).ReadOnly(t.busy).Label("集号").Style(s.Grow(1), s.MinWidth(0))
				})
			})
			ui.Button("确认搜索").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				q := lookup
				q.IsTV = series.Peek()
				query, ok := subtitleQuery(q, name.Peek(), season.Peek(), episode.Peek())
				if !ok {
					t.status.Set("请检查片名和季集编号")
					return
				}
				t.busy.Set(true)
				t.status.Set("")
				ctx, cancel := context.WithTimeout(t.ctx, 14*time.Second)
				a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
					client := newCMSHTTP()
					client.Transport = subLookupTransport{client.Transport}
					defer client.CloseIdleConnections()
					matches, err := tvbox.ManagedSubtitles(ctx, client, query)
					return func() {
						t.busy.Set(false)
						if err != nil {
							t.status.Set("字幕服务暂时不可用")
							return
						}
						available := subtitleTracks(matches)
						if len(available) == 0 {
							t.status.Set("未找到匹配字幕")
							return
						}
						online.Set(available)
						t.status.Set("")
					}
				})
			})
			ui.Button("取消").Style(touchStyle).Disabled(t.busy).OnClick(func() { online.Set(nil); t.status.Set("") })
		})
	}
	ui.Show(func() bool { return len(cues.Get()) > 0 || render != nil && render.script.Get() != "" }, func() {
		if render != nil {
			ui.Text(render.assStatus).Style(mutedStyle)
			ui.Show(func() bool { return render.script.Get() != "" && len(cues.Get()) > 0 }, func() {
				ui.Button("改用文字字幕").Style(touchStyle).OnClick(func() { render.setSubtitle("") })
			})
		}
		subtitleTiming(delay)
		ui.Show(func() bool { return len(cues.Get()) > 0 }, func() { t.subtitleCopyTools(cues, delay) })
		ui.Button("关闭字幕").Style(touchStyle).Disabled(t.busy).OnClick(func() {
			rec.rememberSubtitle("off")
			render.setSubtitle("")
			cues.Set([]subtitleCue{})
			delay.Set(0)
			t.status.Set("")
		})
	})
	if runtime.GOOS == "android" {
		ui.Button("系统投屏").Style(touchStyle).Disabled(t.busy).OnClick(func() { run("castSettings") })
	}
	t.feedback()
}
