package main

import (
	"context"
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
			text = strings.Join(lines[from:i+1], "\n")
		} else {
			continue
		}
		a, b := subtitleTime(start), subtitleTime(end)
		text = strings.TrimSpace(subtitleTags.ReplaceAllString(text, ""))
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
		seen[track.URL] = true
		if len(out) >= 8 {
			break
		}
	}
	return out
}

func readTVSubtitles(ctx context.Context, client *http.Client, track tvSubtitle) []subtitleCue {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, track.url, nil)
	if err != nil || !cmsMediaURL(track.url) {
		return nil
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
	var out []subtitleCue
	var longest int64
	for _, cue := range tvbox.ParseSubtitle(raw, track.url) {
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

func subtitleQuery(q tvbox.OnlineSubQuery, title, season, episode string) (tvbox.OnlineSubQuery, bool) {
	name := watchText(title)
	if name == "" {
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
	}
	return q, true
}

func (a *app) projectionTools(cues *ui.Signal[[]subtitleCue], delay *ui.Signal[int64], render *phoneRender, detail *searchResult, index int) {
	var query tvbox.OnlineSubQuery
	if detail.Title != "" && !detail.live && !detail.short && a.api.inPlaybackScope(detail.Source, false) {
		query = tvbox.OnlineSubQuery{Title: detail.Title, Year: detail.Year, IsTV: len(detail.Episodes) > 1}
		if query.IsTV {
			_, query.Season, _ = tvbox.ParseVodTitle(detail.Title)
			query.Episode = index + 1
		}
	}
	a.subtitleTools(cues, delay, render, detail.tvSubtitles, query)
}

func (a *app) subtitleTools(cues *ui.Signal[[]subtitleCue], delay *ui.Signal[int64], render *phoneRender, tracks []tvSubtitle, lookup tvbox.OnlineSubQuery) {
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
				cues.Set(parsed)
			}
		})
	}
	ui.Button("本地字幕").Style(touchStyle).Disabled(t.busy).OnClick(func() { run("pickSubtitle") })
	showTrack := func(prefix string, track tvSubtitle) {
		ui.Button(prefix + track.label).Style(touchStyle).Disabled(t.busy).OnClick(func() {
			t.busy.Set(true)
			t.status.Set("")
			ctx, cancel := context.WithTimeout(t.ctx, 8*time.Second)
			a.runRequest(ctx, cancel, func(ctx context.Context, _ *apiClient) func() {
				client := newCMSHTTP()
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
				}
			})
		})
	}
	for _, track := range tracks {
		showTrack("片源字幕 · ", track)
	}
	if lookup.Title != "" {
		online := ui.NewSignalFunc([]tvSubtitle(nil), nil)
		name := ui.NewSignal(lookup.Title)
		season, episode := ui.NewSignal(strconv.Itoa(max(1, lookup.Season))), ui.NewSignal(strconv.Itoa(lookup.Episode))
		ui.Button("在线字幕").Style(touchStyle).Disabled(t.busy).OnClick(func() {
			if len(online.Peek()) > 0 {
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
					showTrack("在线 · ", track)
				}
				return
			}
			ui.TextInput(name).ReadOnly(t.busy).Label("字幕搜索片名").Style(s.Width(s.Fill))
			if lookup.IsTV {
				ui.Row().Style(rowStyle).Children(func() {
					ui.TextInput(season).ReadOnly(t.busy).Label("季号").Style(s.Grow(1), s.MinWidth(0))
					ui.TextInput(episode).ReadOnly(t.busy).Label("集号").Style(s.Grow(1), s.MinWidth(0))
				})
			}
			ui.Button("确认搜索").Style(touchStyle).Disabled(t.busy).OnClick(func() {
				query, ok := subtitleQuery(lookup, name.Peek(), season.Peek(), episode.Peek())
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
						online.Set(nil)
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
		ui.Button("关闭字幕").Style(touchStyle).OnClick(func() { render.setSubtitle(""); cues.Set(nil) })
	})
	if runtime.GOOS == "android" {
		ui.Button("系统投屏").Style(touchStyle).Disabled(t.busy).OnClick(func() { run("castSettings") })
	}
	t.feedback()
}
