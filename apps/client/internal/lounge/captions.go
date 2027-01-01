package lounge

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Searches are explicit and scoped to one paired playback. The TV cannot
// supply a title or download URL. Each result gets a playback-local name.
type captionSearch struct {
	client  *http.Client
	episode episode
	mu      sync.Mutex
	results []captionResult
}

type captionResult struct {
	Name string `json:"name"`
	Lang string `json:"lang"`
	File string `json:"file"`
	url  string
}

type captionTransport struct{ next http.RoundTripper }

func (t captionTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.User != nil ||
		(r.URL.Host != "every.film" && r.URL.Host != "subf2m.co") {
		return nil, invalid
	}
	return t.next.RoundTrip(r)
}

func (s *captionSearch) query() tvbox.OnlineSubQuery {
	ep := s.episode
	q := tvbox.OnlineSubQuery{Title: label(ep.film.Title), Year: label(ep.film.year)}
	_, season, _ := tvbox.ParseVodTitle(q.Title)
	if !ep.generated && !ep.movie {
		if n, err := strconv.Atoi(episodeLabel(ep.Name)); err == nil && n > 0 && n < 100000 {
			q.Episode = n
		}
	}
	if q.Episode > 0 || season > 0 {
		q.IsTV, q.Season = true, max(1, season)
	}
	return q
}

func (s *captionSearch) serve(ctx context.Context, w http.ResponseWriter, r *http.Request, leaf string) {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	client := &http.Client{Transport: captionTransport{s.client.Transport}, CheckRedirect: s.client.CheckRedirect}
	if !s.mu.TryLock() {
		w.WriteHeader(429)
		return
	}
	if leaf == "subtitles" {
		defer s.mu.Unlock()
		if s.results == nil {
			q := s.query()
			if q.Title == "" {
				w.WriteHeader(404)
				return
			}
			tracks, err := tvbox.ManagedSubtitles(ctx, client, q)
			if err != nil || ctx.Err() != nil {
				w.WriteHeader(502)
				return
			}
			s.results = []captionResult{}
			for _, sub := range tracks {
				if !strings.HasPrefix(sub.URL, "https://subf2m.co/subtitles/") || !PublicURL(sub.URL) {
					continue
				}
				s.results = append(s.results, captionResult{label(sub.Name), label(sub.Lang), "caption-" + rand.Text() + ".vtt", sub.URL})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.results)
		return
	}
	var raw string
	for _, result := range s.results {
		if result.File == leaf {
			raw = result.url
			break
		}
	}
	s.mu.Unlock()
	if raw == "" {
		w.WriteHeader(404)
		return
	}
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	req.Header.Set("User-Agent", tvbox.DefaultUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		w.WriteHeader(502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > tvbox.MaxSubtitleBytes {
		w.WriteHeader(502)
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, tvbox.MaxSubtitleBytes+1))
	if err != nil || len(data) > tvbox.MaxSubtitleBytes || ctx.Err() != nil {
		w.WriteHeader(502)
		return
	}
	vtt := tvbox.FormatSubtitle(tvbox.ParseSubtitle(data, raw), "vtt")
	if vtt == "" || len(vtt) > tvbox.MaxSubtitleBytes || ctx.Err() != nil {
		w.WriteHeader(502)
		return
	}
	w.Header().Set("Content-Type", "text/vtt; charset=utf-8")
	http.ServeContent(w, r, leaf, time.Time{}, strings.NewReader(vtt))
}
