package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const vodDownloads = "离线缓存与下载任务"

func (m *vodManager) queueRange(c vodCursor, end int, quality string) {
	n := m.queue.enqueue(c, end, quality)
	m.task.status.Set(fmt.Sprintf("已加入 %d 集，跳过 %d 集（已缓存、已排队或队列已满）", n, end-c.index-n))
}
func (m *vodManager) downloadButtons(d *vodFilm, route *ui.Signal[int], show func()) {
	t := m.task
	expanded := ui.NewSignal(false)
	ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
		ui.Button("批量缓存").Style(touchStyle).Disabled(t.busy).OnClick(func() { expanded.Set(!expanded.Peek()) })
		ui.Button(vodDownloads).Style(touchStyle).Disabled(t.busy).OnClick(show)
	})
	ui.Dynamic(func() {
		if !expanded.Get() {
			return
		}
		i := route.Get()
		line := d.detail.Routes[i]
		count := len(line.Episodes)
		if count == 0 {
			return
		}
		start, end := ui.NewSignal("1"), ui.NewSignal(strconv.Itoa(min(count, 100)))
		ui.Textf("%s · 共 %d 项，按下方列表顺序缓存，每批最多 100 项", line.Flag, count).Style(mutedStyle)
		ui.Text("只下载有权保存的内容，使用当前网络。退出账号或关闭应用会停止未完成任务。").Style(mutedStyle)
		ui.Row().Style(rowStyle).Children(func() {
			ui.TextInput(start).Label("从第几项").Style(s.Grow(1), s.MinWidth(0))
			ui.TextInput(end).Label("到第几项").Style(s.Grow(1), s.MinWidth(0))
		})
		ui.Button("加入下载队列").Style(primaryStyle).Disabled(t.busy).OnClick(func() {
			a, e1 := strconv.Atoi(strings.TrimSpace(start.Peek()))
			b, e2 := strconv.Atoi(strings.TrimSpace(end.Peek()))
			if e1 != nil || e2 != nil || a < 1 || b < a || b > count || b-a >= 100 {
				t.status.Set("请输入有效的起止序号，每批最多 100 项")
				return
			}
			h, _ := m.history(d.bookmark())
			quality := ""
			if h.RouteFlag == line.Flag {
				quality = h.Quality
			}
			m.queueRange(vodCursor{d, i, a - 1}, b, quality)
		})
	})
}
func (m *vodManager) downloads() {
	q, t := m.queue, m.task
	selected := ui.NewSignal[*phoneMovie](nil)
	var incoming []byte
	var files map[string]phoneMovie
	view := ui.Current()
	ui.Dynamic(func() {
		if movie := selected.Get(); movie != nil {
			slot := &episodeFrame{jpeg: incoming}
			incoming = nil
			life, stop := context.WithCancel(t.ctx)
			ui.OnCleanup(stop)
			switching := false
			ui.Show(func() bool { return !t.a.fullscreen.Get() }, func() {
				ui.Button("返回下载任务").Style(touchStyle).OnClick(func() { selected.Set(nil) })
				ui.Text(movie.offlineTitle()).Style(titleStyle)
			})
			var next func()
			if target, ok := files[movie.VOD.Next]; ok && target.VOD != nil && target.Source == movie.Source && target.VOD.VodID == movie.VOD.VodID && target.Episode == movie.Episode+1 {
				next = func() {
					view.Post(func() {
						if selected.Peek() != movie || life.Err() != nil || switching {
							return
						}
						if slot.player == nil {
							selected.Set(&target)
							return
						}
						switching = true
						old := slot.player
						slot.pause()
						capture := beginEpisodeCapture(life, old.captureEpisodeFrame)
						go func() {
							frame := capture()
							view.Post(func() {
								switching = false
								if life.Err() == nil && selected.Peek() == movie && slot.player == old {
									incoming = frame
									selected.Set(&target)
								}
							})
						}()
					})
				}
			}
			m.playOffline(*movie, next, slot)
			return
		}
		vodScroll(func() {
			ui.Text(vodDownloads).Style(titleStyle)
			t.feedback()
			ui.Dynamic(func() {
				q.revision.Get()
				ui.Textf("任务 %d / 100 · 退出登录或应用后仅保留已完成文件", len(q.jobs)).Style(mutedStyle)
				vodRows(q.jobs, func(j *vodDownload) {
					ui.Column().Style(sectionStyle).Children(func() {
						ui.Text(j.movie.offlineTitle())
						switch {
						case j.stopping:
							ui.Text("正在取消…")
							return
						case j.issue != "":
							ui.Text(j.issue).Style(dangerStyle)
						case j.cancel != nil:
							ui.Text(func() string { return fmt.Sprintf("下载中 · %.1f MB", float64(j.bytes.Get())/(1<<20)) }).Style(mutedStyle)
						default:
							ui.Text("等待下载").Style(mutedStyle)
						}
						ui.Row().Style(rowStyle).Children(func() {
							if j.issue != "" {
								ui.Button("重试").Style(touchStyle).OnClick(func() { j.issue = ""; q.pump() })
							}
							ui.Button("取消任务").Style(touchStyle).OnClick(func() { q.remove(j) })
						})
					})
				})
				ui.Text("已缓存").Style(titleStyle)
				listPage(t.a, func(context.Context, *apiClient) ([]phoneMovie, error) { return phoneMovies(q.dir), nil }, q.changed, func(items []phoneMovie) {
					files = make(map[string]phoneMovie, len(items))
					for _, item := range items {
						files[item.key()] = item
					}
					vodRows(items, func(movie phoneMovie) {
						if movie.VOD == nil {
							return
						}
						ui.Column().Style(sectionStyle).Children(func() {
							ui.Text(movie.offlineTitle())
							ui.Textf("%.1f MB", float64(movie.Size)/(1<<20)).Style(mutedStyle)
							ui.Row().Style(rowStyle, s.Wrap(true)).Children(func() {
								label := "离线播放"
								if movie.Resume > 0 {
									label = "续播 " + clock(movie.Resume*1000)
								}
								ui.Button(label).Style(primaryStyle).Disabled(t.busy).OnClick(func() { selected.Set(&movie) })
								confirmedAdminAction(t, "删除缓存", "删除「"+movie.offlineTitle()+"」的本机文件？", func() {
									m.run(10*time.Second, func(context.Context) (func(), error) {
										name := filepath.Join(q.dir, movie.key())
										for _, ext := range []string{".media", ".json", ".position"} {
											if err := os.Remove(name + ext); err != nil && !os.IsNotExist(err) {
												return nil, errors.New("无法删除本机文件")
											}
										}
										return func() { delete(q.saved, movie.key()); q.changed() }, nil
									})
								})
							})
						})
					})
				})
			})
		})
	})
}

// WebView2 uses HLS byte ranges into the single cached TS file. Only local
// offsets and durations are interpolated. No remote playlist text is reused.
func (m phoneMovie) localPlaylist() (string, error) {
	var body strings.Builder
	var offset, longest int64
	for _, part := range m.VOD.Parts {
		if part.Size <= 0 || part.Size > m.Size-offset || part.Ticks <= 0 || part.Ticks > 86400*tsClockHz {
			return "", errors.New("缓存索引无效")
		}
		if part.Discontinuity {
			body.WriteString("#EXT-X-DISCONTINUITY\n")
		}
		fmt.Fprintf(&body, "#EXTINF:%.6f,\n#EXT-X-BYTERANGE:%d@%d\nstream\n", float64(part.Ticks)/tsClockHz, part.Size, offset)
		offset += part.Size
		longest = max(longest, part.Ticks)
	}
	if offset != m.Size || longest == 0 {
		return "", errors.New("缓存文件不完整")
	}
	return fmt.Sprintf("#EXTM3U\n#EXT-X-VERSION:4\n#EXT-X-TARGETDURATION:%d\n%s#EXT-X-ENDLIST\n", (longest+tsClockHz-1)/tsClockHz, body.String()), nil
}
func localVideoClient() *http.Client {
	return &http.Client{Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func (m *vodManager) playOffline(movie phoneMovie, next func(), slot *episodeFrame) {
	a, dir := m.task.a, m.queue.dir
	prefs := m.skipSettings(a.store.loadSettings(), movie.VOD.SiteKey, movie.VOD.VodID)
	file := movie.key() + ".media"
	chrome, checkpoint := movie.playback(), movie.checkpoint(dir)
	chrome.transition = slot
	chrome.nextEpisode = next
	if next != nil {
		chrome.canAdvance = func() bool { return true }
	}
	chrome.vodSkip = &vodPlaybackSkip{hasNext: next != nil, seconds: prefs.OutroSeconds}
	var recorder vodRecorder
	save := func(v videoState) {
		checkpoint(v)
		if recorder.advance(v, prefs.AutoNext, next != nil) {
			next()
		}
	}
	chrome.episode = movie.VOD.Label
	if runtime.GOOS == "android" {
		chrome.subtitles = ui.NewSignalFunc([]subtitleCue(nil), nil)
		chrome.textMenu = ui.NewSignal[*boxTextMenu](nil)
		ui.Show(func() bool { return !a.fullscreen.Get() }, func() { boxTextButtons(chrome.textMenu) })
	}
	if runtime.GOOS != "windows" {
		a.playVerifiedMedia(filepath.Join(dir, file), movie.Resume, prefs, false, nil, chrome, save)
		return
	}
	ctx, stop := context.WithCancel(context.Background())
	ui.OnCleanup(stop)
	source, issue := ui.NewSignal(""), ui.NewSignal("")
	a.runRequest(ctx, func() {}, func(ctx context.Context, _ *apiClient) func() {
		mime, playlist := "video/mp4", ""
		if movie.VOD.MKV {
			mime = "video/x-matroska"
		} else if len(movie.VOD.Parts) > 0 {
			var err error
			mime = "video/mp2t"
			playlist, err = movie.localPlaylist()
			if err != nil {
				return func() { issue.Set(err.Error()) }
			}
		}
		raw, err := serveLocalVideo(ctx, dir, file, mime, playlist, movie.Size)
		return func() {
			if err != nil {
				issue.Set(err.Error())
				return
			}
			source.Set(raw)
		}
	})
	ui.Dynamic(func() {
		raw := source.Get()
		if raw == "" {
			ui.Text(func() string { return firstNonempty(issue.Get(), "正在打开缓存…") }).Style(mutedStyle)
			return
		}
		if movie.VOD.MKV {
			a.mkvPlayerWithClient(raw, movie.Resume, prefs, nil, chrome, save, localVideoClient)
		} else {
			a.playResolvedMedia(raw, movie.Resume, prefs, false, nil, chrome, save)
		}
	})
}
