package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type phoneMovie struct {
	Title, Source, ID string
	Episode           int
	Size, Saved       int64
	Resume            int64 `json:"-"`
	Server, Special   bool
	VOD               *vodOfflineInfo `json:",omitempty"`
}

func phoneKey(parts ...any) string {
	b, _ := json.Marshal(parts)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func (m phoneMovie) key() string { return phoneKey(m.Source, m.ID, m.Episode, m.Server) }
func (a *app) phoneDir() string {
	d, ok := a.store.(*deviceStore)
	if !ok || d.dir == "" {
		return ""
	}
	return filepath.Join(d.dir, "downloads", phoneKey(a.api.base, a.username.Peek()))
}

func phoneMovies(dir string) []phoneMovie {
	if dir == "" {
		return nil
	}
	entries, _ := os.ReadDir(dir)
	var out []phoneMovie
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var v phoneMovie
		if err != nil || json.Unmarshal(b, &v) != nil || e.Name() != v.key()+".json" {
			continue
		}
		stat, err := os.Lstat(filepath.Join(dir, v.key()+".media"))
		if err == nil && stat.Mode().IsRegular() && stat.Size() == v.Size && v.Size > 0 {
			if b, err := os.ReadFile(filepath.Join(dir, v.key()+".position")); err == nil {
				if sec, err := strconv.ParseInt(string(b), 10, 64); err == nil && sec > 0 {
					v.Resume = sec
				}
			}
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b phoneMovie) int { return cmp.Compare(b.Saved, a.Saved) })
	return out
}

func acceptOfflineProgress(last videoState, current platformVideoState, scrubbing, seekComplete bool) bool {
	if current.Ended || seekComplete {
		return true
	}
	// Replaying starts a new timeline, even if the previous EOF reported
	// the full duration instead of resetting its position to zero.
	return !scrubbing && (last.Ended || current.Position.Milliseconds() >= last.PositionMS)
}

// A decoder fallback can acknowledge several earlier keyframes without
// playing any of them. Commit the user's seek once the video catches up.
func (s *offlineTailSeek) progress(last videoState, current platformVideoState, scrubbing, seekComplete bool) (save, checkpoint bool) {
	if s.retryFrom > 0 {
		if !current.Ended && (scrubbing || current.Position < s.retryFrom) {
			return false, false
		}
		s.retryFrom = 0
		return true, true
	}
	return acceptOfflineProgress(last, current, scrubbing, seekComplete), seekComplete || current.Ended
}

// Store local checkpoints separately. An interrupted write can only lose
// the resume point and never invalidate the downloaded movie's metadata.
func (m phoneMovie) checkpoint(dir string) func(videoState) {
	path := filepath.Join(dir, m.key()+".position")
	last := m.Resume
	return func(v videoState) {
		if !v.Ready || v.Live || v.DurationMS <= 0 {
			return
		}
		// Ignore the decoder's initial zero and stale ticks after a seek.
		// A confirmed rewind or restart can still move progress backwards.
		sec := v.PositionMS / 1000
		if !v.Ended && (v.PositionMS < 0 || !v.Checkpoint && sec < last) {
			return
		}
		if v.Ended || v.PositionMS >= v.DurationMS {
			sec = 0
		}
		if sec == last || (!v.Checkpoint && !v.Ended && sec-last < 15) {
			return
		}
		if sec == 0 {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return
			}
		} else if err := writePhoneFile(path, []byte(strconv.FormatInt(sec, 10))); err != nil {
			return
		}
		last = sec
	}
}

func (m phoneMovie) serverURL(base string) string {
	return base + offlinePath + "/local?" + url.Values{"source": {m.Source}, "videoId": {m.ID}, "episodeIndex": {strconv.Itoa(m.Episode)}, "file": {"playlist.m3u8"}}.Encode()
}

var serverMediaFile = regexp.MustCompile(`^(playlist\.m3u8|key\.key|segment_[0-9]+\.ts)$`)

func (m phoneMovie) serverPart(base, raw string) (string, error) {
	site, err := url.Parse(base)
	u, e := url.Parse(raw)
	if err != nil || e != nil || u.User != nil || site.Scheme != "https" || u.Scheme != "https" || u.Host != site.Host || u.Path != site.Path+offlinePath+"/local" || u.Fragment != "" {
		return "", errors.New("离线文件来源不符")
	}
	q := u.Query()
	if q.Get("source") != m.Source || q.Get("videoId") != m.ID || q.Get("episodeIndex") != strconv.Itoa(m.Episode) || !serverMediaFile.MatchString(q.Get("file")) {
		return "", errors.New("离线任务不匹配")
	}
	return offlinePath + "/local?" + url.Values{"source": {m.Source}, "videoId": {m.ID}, "episodeIndex": {strconv.Itoa(m.Episode)}, "file": {q.Get("file")}}.Encode(), nil
}

type movieFetch func(context.Context, string) (*http.Response, error)

func (c *apiClient) phoneDownloadURL(ctx context.Context, d searchResult, index int) (string, error) {
	if !hasPlaybackEpisode(d, index) {
		return "", errNoPlayableEpisodes
	}
	if err := c.resolveTVBoxEpisode(ctx, &d, index); err != nil {
		return "", err
	}
	raw := d.Episodes[index]
	// The playback relay rewrites segments to loopback URLs. The offline
	// parser requires HTTPS and must never accept arbitrary relay children.
	// Only a header-free HTTPS master registered for filtering has an
	// original. Leave forced proxies and header-bound media on their route.
	if !d.ProxyMode {
		if original := relayMaster(raw); original != raw && cmsMediaURL(original) && mediaURLProblem(original, c.base) == "" {
			return original, nil
		}
	}
	return raw, nil
}

func (m phoneMovie) fetcher(c *apiClient) movieFetch {
	// Never forward the site session to an upstream CDN or another task.
	direct := &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) > 5 || req.URL.Scheme != "https" || req.URL.User != nil {
			return errors.New("不允许的媒体跳转")
		}
		return nil
	}}
	return func(ctx context.Context, raw string) (*http.Response, error) {
		if m.Server {
			if ctx.Value(movieRangeKey{}) != nil {
				return nil, errMovieRange
			}
			path, err := m.serverPart(c.base, raw)
			if err != nil {
				return nil, err
			}
			return c.open(ctx, "GET", path, "*/*", nil)
		}
		if mediaURLProblem(raw, c.base) != "" {
			return nil, errors.New("仅可下载 HTTPS 原始片源")
		}
		req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
		if err != nil {
			return nil, err
		}
		applyMovieRange(req)
		return direct.Do(req)
	}
}

type moviePlaylist struct {
	variant string
	parts   []hlsPart
	init    *hlsPart
}

func parseMoviePlaylist(base *url.URL, r io.Reader) (moviePlaylist, error) {
	var out moviePlaylist
	var key playlistKey
	var pending movieRange
	var rangedOrMapped, encrypted bool
	var seq uint64
	var ticks int64
	var discontinuity bool
	master, end, header := false, false, false
	groups := hlsAudioGroups{}
	var attrs string
	type candidate struct{ url, audio string }
	var candidates []candidate
	limited := &io.LimitedReader{R: r, N: (4 << 20) + 1}
	scanner := bufio.NewScanner(limited)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !header {
			line = strings.TrimPrefix(line, hlsBOM)
		}
		line = normalizeHLSTag(line)
		switch {
		case line == "#EXTM3U":
			header = true
		case line == "#EXT-X-ENDLIST":
			end = true
		case line == "#EXT-X-GAP", line == "#EXT-X-I-FRAMES-ONLY":
			return out, errors.New("播放列表缺少完整视频分片，请在线播放")
		case strings.HasPrefix(line, "#EXT-X-SKIP:"):
			// A delta update can end with ENDLIST but omit earlier segments.
			// A fresh download has no preceding playlist to merge them from.
			fields := hlsAttributes(strings.TrimPrefix(line, "#EXT-X-SKIP:"))
			if skipped, err := strconv.ParseUint(fields["SKIPPED-SEGMENTS"], 10, 64); err != nil || skipped != 0 {
				return out, errors.New("播放列表缺少完整视频分片，请在线播放")
			}
		case line == "#EXT-X-DISCONTINUITY":
			discontinuity = len(out.parts) > 0
		case strings.HasPrefix(line, "#EXTINF:"):
			value, _, _ := strings.Cut(strings.TrimPrefix(line, "#EXTINF:"), ",")
			ticks = 0
			if seconds, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil && seconds > 0 && seconds <= 86400 {
				ticks = int64(math.Round(seconds * tsClockHz))
			}
		case strings.HasPrefix(line, "#EXT-X-STREAM-INF:"):
			if rangedOrMapped {
				return out, errMovieRange
			}
			master = true
			attrs = strings.TrimPrefix(line, "#EXT-X-STREAM-INF:")
		case strings.HasPrefix(line, "#EXT-X-MEDIA:"):
			if rangedOrMapped {
				return out, errMovieRange
			}
			master = true
			groups.add(strings.TrimPrefix(line, "#EXT-X-MEDIA:"))
		case strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"):
			n, err := strconv.ParseUint(strings.TrimPrefix(line, "#EXT-X-MEDIA-SEQUENCE:"), 10, 64)
			if err != nil {
				return out, errors.New("播放列表序号无效")
			}
			seq = n
		case strings.HasPrefix(line, "#EXT-X-KEY:"):
			k, err := parsePlaylistKey(base, strings.TrimPrefix(line, "#EXT-X-KEY:"))
			if err != nil {
				return out, err
			}
			key = k
			encrypted = encrypted || key.raw != ""
		case strings.HasPrefix(line, "#EXT-X-BYTERANGE:"):
			if master || pending.length != 0 {
				return out, errMovieRange
			}
			var err error
			pending, err = parseMovieRange(strings.TrimPrefix(line, "#EXT-X-BYTERANGE:"))
			if err != nil {
				return out, err
			}
			rangedOrMapped = true
		case strings.HasPrefix(line, "#EXT-X-MAP:"):
			if master || pending.length != 0 || len(out.parts) != 0 || out.init != nil {
				return out, errMovieRange
			}
			init, err := parseMovieInit(base, strings.TrimPrefix(line, "#EXT-X-MAP:"))
			if err != nil {
				return out, err
			}
			out.init = init
			rangedOrMapped = true
		case line == "" || strings.HasPrefix(line, "#"):
			continue
		default:
			var audio string
			if master {
				var valid bool
				_, audio, valid = hlsVariant(attrs)
				attrs = ""
				if !valid {
					continue
				}
			}
			u, err := base.Parse(line)
			if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || !header {
				if master && header {
					// An unusable alternative need not block another HTTPS
					// variant. Never skip a required media segment.
					continue
				}
				return out, errors.New("播放列表地址无效")
			}
			if master {
				if audio == "" && len(candidates) == 0 {
					return moviePlaylist{variant: u.String()}, nil
				}
				candidates = append(candidates, candidate{u.String(), audio})
				continue
			}
			part := key.part(u.String(), seq)
			if pending.offset < 0 {
				// Implicit offsets refer to the preceding media segment,
				// never to the initialization section or a different URL.
				if len(out.parts) == 0 {
					return out, errMovieRange
				}
				prev := out.parts[len(out.parts)-1]
				if prev.raw != part.raw || prev.span.length == 0 {
					return out, errMovieRange
				}
				pending.offset = prev.span.offset + prev.span.length
				if pending.offset > math.MaxInt64-pending.length {
					return out, errMovieRange
				}
			}
			if out.init != nil {
				// Stick to one representation for the entire presentation:
				// independent fMP4 objects or a set of validated byte ranges.
				if (pending.length == 0) != (out.init.span.length == 0) || discontinuity || ticks <= 0 {
					return out, errMovieRange
				}
				// A map can also describe a TS playlist. Only fragmented MP4
				// is supported here; validate the boxes even for opaque URLs.
				if pending.length == 0 && strings.HasSuffix(strings.ToLower(u.Path), ".ts") {
					return out, errMovieRange
				}
			} else if pending.length != 0 && (pending.length < 2*tsSize || pending.length%tsSize != 0) {
				return out, errMovieRange
			}
			part.span, pending = pending, movieRange{}
			part.ticks, part.discontinuity = ticks, discontinuity
			out.parts = append(out.parts, part)
			ticks, discontinuity = 0, false
			seq++
		}
	}
	if scanner.Err() != nil || limited.N == 0 {
		return out, errors.New("播放清单过大或无法读取")
	}
	if master {
		// Audio declarations may follow their variants. Keep master order.
		for _, item := range candidates {
			if item.audio == "" || groups[item.audio] {
				return moviePlaylist{variant: item.url}, nil
			}
		}
		return out, errors.New("没有可单独下载的画质，请在线播放")
	}
	if pending.length != 0 || (rangedOrMapped && encrypted) {
		return out, errMovieRange
	}
	if len(out.parts) == 0 || !end {
		return out, errors.New("需要完整的点播播放列表")
	}
	return out, nil
}
func writePhoneMovie(ctx context.Context, raw string, fetch movieFetch, out io.Writer, progress func(int64)) (int64, error) {
	return writeMovie(ctx, raw, fetch, out, progress, nil)
}

func writeMovie(ctx context.Context, raw string, fetch movieFetch, out io.Writer, progress func(int64), vod *vodOfflineInfo) (int64, error) {
	var total int64
	var parts []hlsPart
	var init *hlsPart
	for range 4 {
		resp, err := fetch(ctx, raw)
		if err != nil {
			return total, errors.New("媒体读取失败")
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return total, fmt.Errorf("媒体请求失败 HTTP %d", resp.StatusCode)
		}
		r := bufio.NewReader(resp.Body)
		head, _ := r.Peek(12)
		if !hasPlaylistHeader(head) {
			defer resp.Body.Close()
			if !mediaHeader(head) {
				return total, errors.New("无法识别的媒体文件")
			}
			if vod != nil && !vod.acceptFile(head) {
				return total, errors.New("当前设备不支持缓存此格式")
			}
			n, err := io.Copy(&phoneWriter{out: out, progress: progress}, r)
			if vod != nil && err != nil {
				return n, errors.New("文件下载中断，请检查网络和本机空间")
			}
			return n, err
		}
		playlist, err := parseMoviePlaylist(resp.Request.URL, r)
		resp.Body.Close()
		if err != nil {
			return total, err
		}
		if playlist.variant != "" {
			raw = playlist.variant
			continue
		}
		parts = playlist.parts
		init = playlist.init
		break
	}
	if len(parts) == 0 {
		return 0, errors.New("播放列表嵌套过多")
	}
	var reader partReader
	if vod != nil {
		for _, part := range parts {
			if part.key != "" || part.ticks <= 0 {
				return 0, errors.New("仅支持未加密且时长完整的点播清单")
			}
		}
	}
	if slices.ContainsFunc(parts, func(part hlsPart) bool { return part.discontinuity }) {
		reader.timeline = new(tsTimeline)
	}
	if init != nil {
		// A single fMP4 initialization section followed by movie fragments
		// plays as an ordinary MP4. Only TS needs a local HLS index.
		n, err := reader.downloadPart(ctx, fetch, out, *init, true, true)
		if err != nil {
			return total, err
		}
		total = n
		progress(total)
	}
	for _, part := range parts {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		if err := reader.prepare(ctx, fetch, part.key); err != nil {
			return total, err
		}
		n, err := reader.downloadPart(ctx, fetch, out, part, init != nil, false)
		if err != nil {
			return total, err
		}
		total += n
		if vod != nil && init == nil {
			vod.Parts = append(vod.Parts, vodOfflinePart{n, part.ticks, part.discontinuity})
		}
		progress(total)
	}
	return total, nil
}
func mediaHeader(p []byte) bool {
	return len(p) >= 12 && (string(p[4:8]) == "ftyp" || string(p[:4]) == "\x1a\x45\xdf\xa3" || p[0] == 0x47 && p[1]&0x80 == 0)
}

type phoneWriter struct {
	out      io.Writer
	n, next  int64
	progress func(int64)
}

func (w *phoneWriter) Write(b []byte) (int, error) {
	n, e := w.out.Write(b)
	w.n += int64(n)
	if w.n >= w.next {
		w.progress(w.n)
		w.next = w.n + 1<<20
	}
	return n, e
}

var activePhoneFiles sync.Map

func (m phoneMovie) save(ctx context.Context, dir, raw string, fetch movieFetch, progress func(int64)) error {
	if dir == "" {
		return errors.New("无法访问应用存储")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return errors.New("无法创建下载目录")
	}
	name := filepath.Join(dir, m.key())
	if _, busy := activePhoneFiles.LoadOrStore(name, true); busy {
		return errors.New("此集正在下载")
	}
	defer activePhoneFiles.Delete(name)
	if _, err := os.Stat(name + ".json"); err == nil {
		return errors.New("本机已保存此集")
	}
	f, err := os.OpenFile(name+".part", os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return errors.New("无法写入本机存储")
	}
	defer os.Remove(f.Name())
	if m.VOD != nil {
		info := *m.VOD
		info.Parts = nil
		m.VOD = &info
	}
	size, err := writeMovie(ctx, raw, fetch, f, progress, m.VOD)
	closed := f.Close()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	if closed != nil || size == 0 {
		return errors.New("保存媒体失败")
	}
	m.Size, m.Saved = size, time.Now().UnixMilli()
	b, _ := json.Marshal(m)
	if err := os.Rename(f.Name(), name+".media"); err != nil {
		return errors.New("保存媒体失败")
	}
	os.Remove(name + ".position")
	if err := writePhoneFile(name+".json", b); err != nil {
		os.Remove(name + ".media")
		os.Remove(name + ".json")
		return errors.New("写入记录失败")
	}
	return nil
}
