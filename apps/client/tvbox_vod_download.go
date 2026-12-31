package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/egoist/mygo/ui"
)

// Persist only display names, catalog identifiers and local segment boundaries.
// A queue entry, including its source configuration, lives for one login only.
type vodOfflineInfo struct {
	SiteKey, VodID, Route, Label string
	Next                         string           `json:",omitempty"`
	MKV                          bool             `json:",omitempty"`
	Parts                        []vodOfflinePart `json:",omitempty"`
}
type vodOfflinePart struct {
	Size, Ticks   int64
	Discontinuity bool `json:",omitempty"`
}

func (i *vodOfflineInfo) acceptFile(head []byte) bool {
	i.MKV = string(head[:4]) == "\x1a\x45\xdf\xa3"
	return runtime.GOOS != "windows" || string(head[4:8]) == "ftyp" || i.MKV
}
func (c vodCursor) offlineMovie() phoneMovie {
	ref := c.film.bookmark()
	ep := c.episode()
	label := firstNonempty(watchText(ep.Name), fmt.Sprintf("第 %d 集", c.index+1))
	// Keep signed URL changes out of the identity for uniquely labelled episodes.
	identity := vodLabel(ep)
	if _, ok := uniqueVODEpisode(c.line(), identity); !ok {
		identity = phoneKey(ep.Name, ep.URL)
	}
	return phoneMovie{Title: ref.Title, Source: ref.SiteKey, ID: phoneKey(ref.VodID, c.line().Flag, identity), Episode: c.index,
		VOD: &vodOfflineInfo{SiteKey: ref.SiteKey, VodID: ref.VodID, Route: watchText(c.line().Flag), Label: label}}
}
func (m phoneMovie) offlineTitle() string {
	return m.Title + " · " + m.VOD.Label + " · " + m.VOD.Route
}

func vodMediaFetcher(client *http.Client, base string, headers map[string]string) movieFetch {
	safe := mergeHeaderMaps(nil, headers)
	return func(ctx context.Context, raw string) (*http.Response, error) {
		if !cmsMediaURL(raw) || platformMediaURLProblem(raw, base) != "" {
			return nil, errCMS
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return nil, errCMS
		}
		for k, v := range safe {
			req.Header.Set(k, v)
		}
		applyMovieRange(req)
		return client.Do(req)
	}
}

type vodDownload struct {
	cursor         vodCursor
	movie          phoneMovie
	quality, issue string
	bytes          *ui.Signal[int64]
	cancel         context.CancelFunc
	stopping       bool
}

func (j *vodDownload) save(ctx context.Context, p vodProfile, dir string, progress func(int64)) error {
	c := j.cursor
	src := c.film.hit.source
	resolve, stop := context.WithTimeout(ctx, androidSourceTimeout)
	defer stop()
	r, err := p.episodeResolver(resolve, src.sel.cfg, src.page, c.film.detail.Vod.ID, c.line().Flag, c.episode())
	if err != nil {
		return errVODParse
	}
	r.preferred, r.download = j.quality, true
	v, err := r.next(resolve, p, p.api.base, map[string]bool{})
	if err != nil {
		return errors.New("无法解析可缓存的 HTTPS 视频，请换线路")
	}
	stop()
	client := *p.http
	client.Timeout = 30 * time.Minute
	err = j.movie.save(ctx, dir, v.media, vodMediaFetcher(&client, p.api.base, v.headers), progress)
	if err != nil {
		// Keep transport and filesystem errors (including URL query strings) private.
		var path *os.PathError
		if errors.As(err, &path) {
			return errors.New("写入失败，请检查本机空间")
		}
		return err
	}
	return nil
}

// All queue mutations run on the UI thread. Only the active worker reads its
// immutable selection. A cancellation completes before the next worker starts.
type vodQueue struct {
	profile  vodProfile
	dir      string
	jobs     []*vodDownload
	saved    map[string]bool
	revision *ui.Signal[int]
	post     func(func())
	closed   bool
}

func (a *app) downloadsFor(p vodProfile) *vodQueue {
	if q := a.vodQueue; q != nil {
		if q.profile.dir == p.dir && q.profile.api == p.api {
			return q
		}
		q.close()
	}
	q := &vodQueue{profile: p, dir: filepath.Join(p.dir, "downloads"), saved: map[string]bool{}, revision: ui.NewSignal(0), post: func(f func()) { a.win.Update(f) }}
	a.vodQueue = q
	return q
}
func (q *vodQueue) close() {
	q.closed = true
	for _, j := range q.jobs {
		if j.cancel != nil {
			j.cancel()
		}
	}
	q.jobs = nil
}
func (q *vodQueue) changed() { q.revision.Set(q.revision.Peek() + 1) }
func (q *vodQueue) enqueue(c vodCursor, end int, quality string) int {
	if q.closed || c.film.bookmark().VodID == "" || c.index < 0 || end > len(c.line().Episodes) || end-c.index > 100 {
		return 0
	}
	before := len(q.jobs)
	for ; c.index < end && len(q.jobs) < 100; c.index++ {
		movie := c.offlineMovie()
		if next, ok := c.step(1); ok {
			movie.VOD.Next = next.offlineMovie().key()
		}
		key := movie.key()
		if q.saved[key] || slices.ContainsFunc(q.jobs, func(j *vodDownload) bool { return j.movie.key() == key }) {
			continue
		}
		q.jobs = append(q.jobs, &vodDownload{cursor: c, movie: movie, quality: quality, bytes: ui.NewSignal(int64(0))})
	}
	n := len(q.jobs) - before
	if n > 0 {
		q.pump()
	}
	return n
}
func (q *vodQueue) remove(j *vodDownload) {
	if j.cancel != nil {
		j.stopping = true
		j.cancel()
	} else if i := slices.Index(q.jobs, j); i >= 0 {
		q.jobs = slices.Delete(q.jobs, i, i+1)
	}
	q.changed()
}
func (q *vodQueue) pump() {
	if q.closed {
		return
	}
	defer q.changed()
	if slices.ContainsFunc(q.jobs, func(j *vodDownload) bool { return j.cancel != nil }) {
		return
	}
	for _, j := range q.jobs {
		if j.issue != "" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		j.cancel = cancel
		j.bytes.Set(0)
		go func() {
			var last time.Time
			err := j.save(ctx, q.profile, q.dir, func(n int64) {
				if time.Since(last) < 250*time.Millisecond {
					return
				}
				last = time.Now()
				q.post(func() {
					if !q.closed && j.cancel != nil {
						j.bytes.Set(n)
					}
				})
			})
			cancel()
			q.post(func() {
				if q.closed {
					return
				}
				j.cancel = nil
				if err == nil {
					q.saved[j.movie.key()] = true
				}
				if err == nil || j.stopping {
					if i := slices.Index(q.jobs, j); i >= 0 {
						q.jobs = slices.Delete(q.jobs, i, i+1)
					}
				} else if errors.Is(err, context.DeadlineExceeded) {
					j.issue = "下载超时"
				} else {
					j.issue = err.Error()
				}
				q.pump()
			})
		}()
		return
	}
}
