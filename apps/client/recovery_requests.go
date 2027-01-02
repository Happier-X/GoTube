package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func (c *apiClient) inPlaybackScope(source string, special bool) bool {
	return source != "" && source != "directplay" && c.scope.special(source) == special && (!special || c.scope.enabled())
}

// Only the exact original source and ID can supply missing history metadata.
// Never guess a year from the first other search result.
func historyIdentity(item searchResult, rows []searchResult) searchResult {
	for _, row := range rows {
		if row.Source != item.Source || row.ID != item.ID || (item.Title != "" && !compatibleTitle(item, row)) {
			continue
		}
		if identifiable(row) {
			return fillIdentity(row, item)
		}
	}
	return item
}

type seasonLookupKey struct{}

var seasonSuffix = regexp.MustCompile(`第[\s　]*[一二三四五六七八九十百零〇两0-9０-９]{1,4}[\s　]*季$`)

// Some providers index only the series title. Keep the complete title for
// matching, caching and remote requests. Retry if the requested season is absent.
func seasonLookup(ctx context.Context, title string) context.Context {
	full := strings.TrimSpace(title)
	base := strings.TrimSpace(seasonSuffix.ReplaceAllString(full, ""))
	if base != full && len([]rune(base)) >= 2 {
		return context.WithValue(ctx, seasonLookupKey{}, base)
	}
	return ctx
}

// A cold search can time out before the first usable batch. Retry once as
// a refresh, while keeping the playback deadline and the picker's cancellation.
func (c *apiClient) streamAlternates(ctx context.Context, item searchResult, index int, special, refresh, retry bool, limit time.Duration, emit func([]searchResult)) error {
	if !special {
		ctx = seasonLookup(ctx, item.Title)
	}
	first, stop := context.WithTimeout(ctx, limit)
	found := false
	err := c.streamScopedOptions(first, item.Title, special, false, refresh, func(batch []searchResult) {
		if !found && len(androidSourceCandidates(item, index, batch)) > 0 {
			found = true
		}
		emit(batch)
	})
	stop()
	if err == nil || found || !retry || special || refresh || ctx.Err() != nil || isSessionFailure(err) || !c.inPlaybackScope(item.Source, false) {
		return err
	}
	var network net.Error
	if !errors.Is(err, context.DeadlineExceeded) && !(errors.As(err, &network) && network.Timeout()) {
		return err
	}
	second, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return c.streamScopedOptions(second, item.Title, false, false, true, emit)
}

func (c *apiClient) discoverAndroid(ctx context.Context, item searchResult, index int, special bool, emit func(searchResult, []searchResult)) error {
	if !c.inPlaybackScope(item.Source, special) {
		return errSpecialDisabled
	}
	if !identifiable(item) {
		// Old records with a title can stream results while the exact source
		// supplies a year or Douban ID. Both paths publish only to the UI queue.
		lookup := func(anchor searchResult) searchResult {
			meta, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			d, err := c.detailMetadata(meta, anchor.Source, anchor.ID, false, -1)
			if err == nil && (d.Source == "" || d.Source == anchor.Source) && (d.ID == "" || d.ID == anchor.ID) {
				d.Source, d.ID = anchor.Source, anchor.ID
				return historyIdentity(anchor, []searchResult{d})
			}
			return anchor
		}
		if strings.TrimSpace(item.Title) == "" {
			item = lookup(item)
			if identifiable(item) {
				emit(item, nil)
			}
		} else {
			done := make(chan struct{})
			go func(anchor searchResult) {
				defer close(done)
				if meta := lookup(anchor); ctx.Err() == nil && identifiable(meta) {
					emit(meta, nil)
				}
			}(item)
			defer func() { <-done }()
		}
	}
	if strings.TrimSpace(item.Title) == "" {
		return nil
	}
	return c.streamAlternates(ctx, item, index, special, false, true, 12*time.Second, func(batch []searchResult) {
		if ctx.Err() == nil && c.inPlaybackScope(item.Source, special) {
			if !identifiable(item) {
				item = historyIdentity(item, batch)
			}
			emit(item, batch)
		}
	})
}

func androidMediaKey(media string) string {
	// Fragments never reach the media server. Keep signed query strings intact.
	key, _, _ := strings.Cut(relayMaster(media), "#")
	return key
}

type androidResolved struct {
	watchStart *episodeStart
	// One-based provider slot, zero until a detail response has been validated.
	providerEpisode        int
	share                  driveShare
	detail                 searchResult
	media, direct, problem string
	sourceFailed           bool
}

// A missing episode, a conflicting identity, or an account error says
// nothing about the source's ability to serve the next title.
func sourceUnavailable(err error) bool {
	if site, ok := errors.AsType[*apiError](err); ok {
		if site.Status == 400 || site.Status == 403 {
			return site.Message == "无效的API来源" || site.Message == "无权使用此源"
		}
		return site.Status == 429 || site.Status >= 500 && site.Status < 600 && site.Message != "该源无可用分集"
	}
	if issue, ok := errors.AsType[spiderIssue](err); ok {
		switch issue {
		case "download", "reply", "init", "class", "library", "archive", "digest", "script", "process", "timeout":
			return true
		}
		return issue.nativeFailure()
	}
	return false
}

// Keep provider responses, URLs and plugin arguments out of the error panel.
func playbackFailure(err error, fallback string) string {
	var issue spiderIssue
	var site *apiError
	var network net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "获取播放地址超时"
	case errors.As(err, &issue):
		return issue.Error()
	case errors.Is(err, errSpider):
		return errSpider.Error()
	case errors.Is(err, errCMS):
		return errCMS.Error()
	case errors.Is(err, errNoPlayableEpisodes):
		return errNoPlayableEpisodes.Error()
	case isSessionFailure(err):
		return "登录已过期，请重新登录"
	case errors.As(err, &site):
		switch site.Status {
		case 400, 403, 404:

			msg := site.Message
			if msg == "" {
				msg = http.StatusText(site.Status)
			}
			where := strings.TrimPrefix(site.Path, "/api") + " HTTP " + strconv.Itoa(site.Status)
			if site.SourceParam != "" {
				where += " [" + truncateRunes(site.SourceParam, 36) + "]"
			}
			return truncateRunes(msg+" · "+where, 150)
		case 429:
			return "片源请求过于频繁，请稍后重试"
		case 500:
			switch site.Message {
			case "该源无可用分集":
				return "片源没有返回可播放的分集，请尝试其他片源"
			case "源未绑定运行服务":
				return "片源未绑定运行服务，请联系管理员"
			default:
				return "站点处理片源请求失败（500），请尝试其他片源"
			}
		case 502, 503, 504:
			return "片源服务暂时不可用，请稍后重试或换源"
		}
	case errors.As(err, &network):
		return "网络连接失败，请检查网络后重试"
	}
	return fallback
}

// Retry only the foreground primary within its original deadline. The
// alternate-source race runs independently and cancels this wait if it wins.
func (c *apiClient) primaryEpisodeList(ctx context.Context, item searchResult, index int) (searchResult, error) {
	d, err := c.playbackEpisodeList(ctx, item, index)
	if err == nil || ctx.Err() != nil || c.scope.special(item.Source) {
		return d, err
	}
	var site *apiError
	transient := errors.Is(err, spiderIssue("busy")) || errors.Is(err, spiderIssue("loading")) ||
		(errors.As(err, &site) && (site.Status == 502 || site.Status == 503 || site.Status == 504))
	if !transient {
		return d, err
	}
	select {
	case <-ctx.Done():
		return searchResult{}, ctx.Err()
	case <-time.After(250 * time.Millisecond):
		return c.playbackEpisodeList(ctx, item, index)
	}
}

func (c *apiClient) resolveAndroid(ctx context.Context, item, original searchResult, index int, alternate, special bool) androidResolved {
	return c.resolvePlayback(ctx, item, original, index, alternate, special, nil)
}

func (c *apiClient) resolvePlayback(ctx context.Context, item, original searchResult, index int, alternate, special bool, initial *watchDetail) androidResolved {
	var result androidResolved
	if item.Source != "directplay" && !c.inPlaybackScope(item.Source, special) || alternate && item.Source == "directplay" {
		result.problem = "当前来源不可用"
		return result
	}
	item.short = original.short
	var d searchResult
	var err error
	requestedIndex := index
	label := item.routeLabel(index)
	lookup := -1
	if initial != nil {
		d, err = initial.detail, initial.err
	} else if alternate {
		lookup = sourceLookupIndex(original, item, index)
		d, err = c.playbackEpisodeList(ctx, item, lookup)
	} else {
		lookup = index
		// A history slot can move when a provider prepends a new release.
		// Ask for all playable paths once, before selecting the current slot.
		if item.historyRoute {
			lookup = -1
		}
		d, err = c.primaryEpisodeList(ctx, item, lookup)
	}
	if ctx.Err() != nil || err != nil {
		result.sourceFailed = ctx.Err() == nil && sourceUnavailable(err)
		result.problem = playbackFailure(err, "获取播放详情失败")
		if ctx.Err() == context.DeadlineExceeded {
			result.problem = "获取播放地址超时"
		}
		return result
	}
	if (d.Source != "" && d.Source != item.Source) || (d.ID != "" && d.ID != item.ID) {
		result.problem = "详情来源不匹配"
		return result
	}
	d = fillIdentity(d, item)
	if alternate && initial != nil && initial.choice != nil {
		start := initial.choice.start(original, d, index)
		index = start.index
		result.watchStart = &start
	} else if alternate {
		index = sourceEpisodeIndex(original, d, index)
	} else if numberedEpisode(label) != "" && completeEpisodeLabels(&d) {
		var slots historyEpisodeSlots
		index = slots.match(&d, label)
	} else if label != "" && !sameEpisode(original, d, index) {
		index = -1
	}
	if index < 0 || (item.Title != "" && !compatibleTitle(item, d)) || (alternate && !sameAndroidTitle(original, d)) {
		result.problem = "详情与当前影片或分集不匹配"
		return result
	}
	// A newly prepended episode may have moved the selected slot while
	// the picker was open. Never use a proxy ticket issued for the old slot.
	// The full response re-enters with lookup unset, so this runs at most once.
	if lookup >= 0 && index != lookup && len(d.PlaybackURLs) > 0 && (index >= len(d.PlaybackURLs) || d.PlaybackURLs[index] == "") {
		full, fetchErr := c.playableDetail(ctx, item.Source, item.ID, true, -1)
		return c.resolvePlayback(ctx, item, original, requestedIndex, alternate, special, &watchDetail{detail: full, err: fetchErr})
	}
	if !alternate && label != "" {
		d.routeEpisodeSlot = index + 1
	}
	result.providerEpisode = index + 1
	result.detail = d
	if item.Source != "directplay" {
		if err := c.resolveTVBoxEpisode(ctx, &d, index); err != nil || ctx.Err() != nil {
			result.sourceFailed = ctx.Err() == nil && sourceUnavailable(err)
			result.problem = playbackFailure(err, "获取播放地址失败")
			if share, ok := err.(driveShare); ok && ctx.Err() == nil && !special {
				result.share = share
				result.problem = share.Error()
			}
			return result
		}
	}
	result.detail = d
	if !hasPlaybackEpisode(d, index) {
		result.problem = "该源缺少当前分集"
		return result
	}
	result.media = c.playableVOD(ctx, &d, index)
	result.problem = mediaURLProblem(result.media, c.base)
	if result.problem != "" && !result.detail.ProxyMode {
		if wrapped, werr := c.preparePlayableMedia(ctx, result.media, nil); werr == nil && wrapped != "" {
			result.media = wrapped
			result.problem = mediaURLProblem(result.media, c.base)
		}
	}
	if result.problem != "" {
		result.direct = androidDirectVODFallback(&d, index, result.media, c.base)
	}
	return result
}

// A slow primary keeps one slot. The UI supplies a growing list of candidates,
// including late SSE batches. Limit fresh detail requests and cancel the
// losing requests when one is playable. Never probe media URLs here.
const androidDetailConcurrency = 2

type androidSourceRecovery struct {
	index        int
	position     int64
	generation   uint64
	tried, media map[string]bool
	alternates   int
	disabled     bool
}

func (r *androidSourceRecovery) begin(item searchResult) uint64 {
	r.generation++
	r.tried[detailPath(item.Source, item.ID)] = true
	return r.generation
}

func (r *androidSourceRecovery) next(items []searchResult) (searchResult, bool) {
	if !r.disabled {
		for _, item := range items {
			if !r.tried[detailPath(item.Source, item.ID)] {
				return item, true
			}
		}
	}
	return searchResult{}, false
}

// Reject late player events before they can also update history or advance episodes.
func (r *androidSourceRecovery) observe(generation uint64, current videoState) bool {
	if generation != r.generation || !current.Ready || current.Live {
		return false
	}
	// A decoder can report EOF without a duration. Allow auto-next without
	// treating the missing timestamp as a request to restart this episode.
	if current.DurationMS <= 0 {
		return current.Ended
	}
	if current.PositionMS <= 0 && !current.Checkpoint {
		return false
	}
	r.position = max(0, current.PositionMS/1000)
	return true
}
