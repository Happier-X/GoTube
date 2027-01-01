package main

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	androidHedgeAfter    = 1200 * time.Millisecond
	androidSourceTimeout = 9 * time.Second
	androidRecoveryLimit = 30 * time.Second
	androidWarmAfter     = 3 * time.Second
	androidSeekLimit     = 8 * time.Second
)

// Keep a high-water mark. Repeated ticks, jitter backwards and a seek landing
// are not proof that the decoder has started advancing the playback clock.
type androidPlaybackStall struct {
	data          bufferWatch
	since, growth time.Time
	position      time.Duration
	buffered      int
	started       bool
	canReport     bool
	vod, wasReady bool
}

// Ready can flicker during a rebuffer. Only the first preparation gets a
// fresh startup window. A later Ready callback is not playback progress.
func (s *androidPlaybackStall) ready(now time.Time, position time.Duration, buffered int, seeking bool) {
	if !s.vod || !s.wasReady && !seeking {
		s.reset(now, position, buffered)
	}
	s.wasReady = true
}

func (s *androidPlaybackStall) reset(now time.Time, position time.Duration, buffered int) {
	s.data = bufferWatch{}
	s.since, s.position, s.buffered, s.growth = now, position, buffered, time.Time{}
	s.canReport = false
}
func (s *androidPlaybackStall) advance(now time.Time, position time.Duration) bool {
	if position < s.position+250*time.Millisecond {
		return false
	}
	s.started = true
	s.reset(now, position, s.buffered)
	s.canReport = true
	return true
}

// Re-arm only after new playback progress, never on a timer or a seek.
func (s *androidPlaybackStall) reportStall(now time.Time, ready, seeking bool) bool {
	if !s.canReport || !ready || seeking || now.Sub(s.since) < androidWarmAfter {
		return false
	}
	s.canReport = false
	return true
}

// MyDouyin PlaybackDiagnostics.kt, VodNoDataTracker and VodStallTracker.
// Position is the end of the current contiguous buffered range, not a
// percentage of total duration (which may not change for a long episode).
type mediaBuffer struct {
	waiting bool
	end     time.Duration
}
type bufferWatch struct {
	since, full time.Time
	end         time.Duration
}

const noMediaData = "连续 10 秒没有收到新播放数据"
const decoderStalled = "数据已缓冲，但解码器未能继续播放"

func (b *bufferWatch) observe(now time.Time, pos time.Duration, sample mediaBuffer) string {
	if !sample.waiting {
		*b = bufferWatch{}
		return ""
	}
	if b.since.IsZero() || sample.end != b.end {
		b.since, b.end = now, sample.end
	}
	if sample.end-pos < 5*time.Second {
		b.full = time.Time{}
	} else if b.full.IsZero() {
		b.full = now
	} else if now.Sub(b.full) >= 8*time.Second {
		return decoderStalled
	}
	if now.Sub(b.since) >= 10*time.Second {
		return noMediaData
	}
	return ""
}

func (s *androidPlaybackStall) checkMedia(now time.Time, current platformVideoState, seeking bool, percent int, sample mediaBuffer) (bool, string) {
	if s.vod && s.started && !seeking && sample.waiting {
		return false, s.data.observe(now, current.Position, sample)
	}
	if !s.data.since.IsZero() {
		s.reset(now, current.Position, percent)
	}
	return s.check(now, current.Ready, seeking, percent)
}

func (s *androidPlaybackStall) check(now time.Time, ready, seeking bool, percent int) (bool, string) {
	if percent > s.buffered {
		if s.buffered >= 0 {
			s.growth = now
		}
		s.buffered = percent
	}
	elapsed := now.Sub(s.since)
	limit, reason := 8*time.Second, "播放进度停滞"
	switch {
	case s.vod && seeking:
		limit, reason = androidSeekLimit, "未能定位到播放进度"
	case s.vod && s.wasReady && s.started && !ready:
		reason = "重新缓冲超时"
	case s.vod && (ready || s.wasReady) && !s.started:
		// MyDouyin dramaLineWait. The platform players expose the media
		// clock, but no first-picture callback.
		limit, reason = 5*time.Second, "媒体就绪后未能起播"
	case !ready:
		limit, reason = 9*time.Second, "等待媒体就绪超时"
	case seeking:
		limit, reason = androidSeekLimit, "未能定位到播放进度"
	case !s.started:
		limit, reason = 6*time.Second, "媒体就绪后未能起播"
	}
	// A growing buffer buys a short grace period, never an unlimited wait.
	if !seeking && now.Sub(s.growth) < 3*time.Second && elapsed < limit+4*time.Second {
		return false, ""
	}
	if elapsed >= limit {
		return false, reason
	}
	return elapsed >= androidWarmAfter, ""
}

func knownYear(y string) bool {
	y = strings.TrimSpace(y)
	return len(y) == 4 && atoi(y) > 0
}

func identifiable(v searchResult) bool {
	return strings.TrimSpace(v.Title) != "" && (knownYear(v.Year) || v.DoubanID > 0)
}

func titleKey(v string) string { return strings.Join(strings.Fields(v), "") }

// Normalize typography only. Preserve numbers, season markers and subtitles.
var watchPunctuation = strings.NewReplacer("：", ":", "－", "-", "—", "-", "・", "·", "（", "(", "）", ")")

func watchTitleKey(v string) string {
	return strings.ToLower(watchPunctuation.Replace(titleKey(v)))
}

// Preserve season markers in titles. A missing year requires the same
// positive Douban ID. Neither field may override a conflicting known value.
func compatibleTitle(a, b searchResult) bool {
	left, right := watchTitleKey(a.Title), watchTitleKey(b.Title)
	if left != right {
		left, right = playbackTitleKey(a.Title), playbackTitleKey(b.Title)
	}
	return left != "" && left == right &&
		(!knownYear(a.Year) || !knownYear(b.Year) || strings.TrimSpace(a.Year) == strings.TrimSpace(b.Year)) &&
		(a.DoubanID <= 0 || b.DoubanID <= 0 || a.DoubanID == b.DoubanID)
}
func sameAndroidTitle(a, b searchResult) bool {
	return compatibleTitle(a, b) && ((knownYear(a.Year) && knownYear(b.Year)) || (a.DoubanID > 0 && a.DoubanID == b.DoubanID))
}

func fillIdentity(d, fallback searchResult) searchResult {
	if strings.TrimSpace(d.Title) == "" {
		d.Title = fallback.Title
	}
	if !knownYear(d.Year) {
		d.Year = fallback.Year
	}
	if d.DoubanID <= 0 {
		d.DoubanID = fallback.DoubanID
	}
	d.routeEpisode = fallback.routeEpisode
	d.routeEpisodeSlot = fallback.routeEpisodeSlot
	d.historyRoute = fallback.historyRoute
	d.Source, d.ID, d.short = fallback.Source, fallback.ID, fallback.short
	return d
}

func hasPlaybackEpisode(item searchResult, index int) bool {
	return index >= 0 && index < len(item.Episodes) && strings.TrimSpace(item.Episodes[index]) != ""
}

var episodeNumber = regexp.MustCompile("^(?:第|EP?|集)?0*([0-9]+)(?:集|话|話|期)?$")
var seasonEpisode = regexp.MustCompile("^S0*([0-9]+)E0*([0-9]+)$")

const chineseOrdinal = `[一二三四五六七八九十]{1,3}`

var chineseSeasonEpisode = regexp.MustCompile(`^第[\s　]*(\d{1,3}|` + chineseOrdinal + `)[\s　]*季[\s　]*第[\s　]*(\d{1,5}|` + chineseOrdinal + `)[\s　]*[集话話期]`)

// Named drive files may include a year before the season and encoding
// details after it. Accept one delimited marker and only known quality tags.
var fileSeasonMarker = regexp.MustCompile(`(?:^|[.\s　_-])(S\d{1,3}E\d{1,5})`)
var fileQualitySuffix = regexp.MustCompile(`^(?:[.\s　_-]+(?:(?:480|576|720|1080|1440|2160|4320)P|[48]K|WEB-?DL|WEBRIP|BLURAY|HEVC|AVC|[HX]26[45]|HDR(?:10)?|SDR|AAC))*$`)
var fileEpisodeConflict = regexp.MustCompile(`(?:^|[.\s　_-])(?:` + episodeMarker + `|S\d+|合集|PART[._ -]*\d)(?:$|[.\s　_-])`)

const episodeMarker = `S\s*\d+\s*E\s*\d+|EP?\s*\d+|第?\s*\d+\s*[集话話期]`

const episodeRangeSeparator = `[-~～至到、&＆+＋/／－]`

var titledEpisode = regexp.MustCompile(`^(` + episodeMarker + `)[\s：:　]`)
var splitEpisodeDigits = regexp.MustCompile(`\d[\s　]+\d`)
var episodeFraction = regexp.MustCompile(`^\d+/\d+$`)
var episodePart = regexp.MustCompile(`S\d+E\d+|^(?:第[一二三四五六七八九十百零〇两0-9]+季第|` + episodeMarker + `|(?:\d{1,3})?[上中下](?:集|篇|部|半|[._-]|$)|` +
	`\d{1,3}(?:(?:` + episodeRangeSeparator + `| )(?:第|EP?)?\d|合集|PART[._-]*\d))`)
var episodeExtra = regexp.MustCompile(`预告|預告|花絮|片段|片花|番外|彩蛋|特别篇|特別篇|试看|試看|TRAILER|PREVIEW|` +
	`PART[\s　._-]*\d|[（(【\[][上中下](?:集|篇|部|半)?[）)】\]]|^[上中下](?:集|篇|部|半|[\s　:：._-]|$)|` +
	`^合集(?:版|$|[\s　:：._-])|^[（(【\[]\d+[/／]\d+[）)】\]]|` +
	`^(?:` + episodeRangeSeparator + `[\s　]*)?(?:第[一二三四五六七八九十百零〇两]+(?:[集话話期](?:$|[\s　:：])|季[\s　]*第)|(?:第\s*|EP?\s*|S\s*\d+\s*E\s*)?\d)`)

// Fold only the full-width characters used in episode notation. Keep the
// provider's original titles and slot numbers for display and playback.
func episodeNotation(label string) string {
	return strings.Map(func(r rune) rune {
		if r >= '０' && r <= '９' || r == 'Ｅ' || r == 'Ｐ' || r == 'Ｓ' || r == 'ｅ' || r == 'ｐ' || r == 'ｓ' {
			return r - '０' + '0'
		}
		return r
	}, label)
}

var ordinalDigit = map[string]string{"一": "1", "二": "2", "三": "3", "四": "4", "五": "5", "六": "6", "七": "7", "八": "8", "九": "9"}

// The pattern supplies either decimal digits or a short Chinese ordinal.
// Reject ambiguous digit strings such as 一二 rather than guessing.
func episodeOrdinal(s string) string {
	if s == "" || s[0] >= '0' && s[0] <= '9' {
		return s
	}
	tens, ones, ok := strings.Cut(s, "十")
	if !ok {
		return ordinalDigit[s]
	}
	hi, lo := ordinalDigit[tens], ordinalDigit[ones]
	if tens == "" {
		hi = "1"
	}
	if ones == "" {
		lo = "0"
	}
	if hi == "" || lo == "" {
		return ""
	}
	return hi + lo
}

// Only convert an explicit season and episode at the start of an episode
// label. Keep the suffix for preview, split file and range checks.
func episodeLabelNotation(raw string) string {
	s := episodeNotation(strings.TrimSpace(raw))
	if strings.HasPrefix(s, "第") && strings.Contains(s, "季") {
		if m := chineseSeasonEpisode.FindStringSubmatch(s); m != nil {
			season, episode := episodeOrdinal(m[1]), episodeOrdinal(m[2])
			tail := s[len(m[0]):]
			if season != "" && episode != "" && (tail == "" || tail[0] < '0' || tail[0] > '9') {
				return "S" + season + "E" + episode + tail
			}
		}
	}
	return s
}

func numberedEpisodeKey(raw string) string {
	label := numberedEpisode(raw)
	if label == "" {
		return ""
	}
	if m := episodeNumber.FindStringSubmatch(label); m != nil {
		return m[1]
	}
	if m := seasonEpisode.FindStringSubmatch(label); m != nil {
		return m[1] + "/" + m[2]
	}
	return ""
}

func episodeKey(v searchResult, index int) string {
	raw := episodeLabelForMatch(v, index)
	if key := numberedEpisodeKey(raw); key != "" {
		return key
	}
	// Removing the separator would make "2 3" collide with episode 23.
	if splitEpisodeDigits.MatchString(episodeNotation(raw)) {
		return strings.ToUpper(strings.Join(strings.Fields(raw), " "))
	}
	key := strings.ToUpper(titleKey(raw))
	// Season keys use "season/episode". A provider's literal "2/3"
	// describes a part or count and must not resolve to S02E03.
	if episodeFraction.MatchString(key) {
		return "fraction:" + key
	}
	return key
}

// Positional matches are unsafe when one playlist inserts a trailer
// before an unnamed episode. Never infer a new slot from this count.
func extrasBefore(d *searchResult, index int) int {
	if index <= 0 || d.short || d.live || d.Source == "directplay" {
		return 0
	}
	count := 0
	for _, title := range d.EpisodeTitles[:min(index, len(d.EpisodeTitles))] {
		if title != "" && bonusEpisode(title) {
			count++
		}
	}
	return count
}

func sameEpisode(a, b searchResult, index int) bool {
	if !sameEpisodeLabel(a, b, index) {
		return false
	}
	var left, right historyEpisodeSlots
	return !left.conflicts(&a, episodeLabelForMatch(b, index), index) &&
		!right.conflicts(&b, episodeLabelForMatch(a, index), index)
}

func sameEpisodeLabel(a, b searchResult, index int) bool {
	x, y := episodeKey(a, index), episodeKey(b, index)
	// A single URL can be a trailer. Neither an unnamed slot nor a
	// different movie quality label makes it a substitute for the film.
	if bonusEpisode(episodeLabelForMatch(a, index)) || bonusEpisode(episodeLabelForMatch(b, index)) {
		return x != "" && x == y
	}
	// Unresolved episode markers and split files are not movie quality
	// labels. Only reuse them when the provider labels agree.
	if x != y && (episodePart.MatchString(episodeLabelNotation(x)) || episodePart.MatchString(episodeLabelNotation(y))) {
		return false
	}
	if index == 0 && len(a.Episodes) == 1 && len(b.Episodes) == 1 && atoi(x) < 0 && atoi(y) < 0 && !strings.Contains(x+y, "/") {
		return true
	}
	if x != "" && y != "" {
		return x == y
	}
	if extrasBefore(&a, index) != extrasBefore(&b, index) {
		return false
	}
	// With only one explicit number, require it to agree with the slot.
	label := x + y
	if strings.Contains(label, "/") {
		return false
	}
	if n := atoi(label); n >= 0 && label != "" {
		return n == index+1
	}
	return true
}

// Only explicit, unique episode numbers can move across provider slots.
// Never reorder the provider arrays: playback URLs, plugin tokens and history
// all use the provider's own index.
func sourceEpisodeIndex(from, to searchResult, index int) int {
	if index < 0 {
		return -1
	}
	key := numberedEpisodeKey(episodeLabelForMatch(from, index))
	if !from.short && !to.short && key != "" {
		match := -1
		for i, title := range to.EpisodeTitles {
			if numberedEpisodeKey(title) != key {
				continue
			}
			if match >= 0 {
				return -1
			}
			match = i
		}
		if match >= 0 {
			return match
		}
	}
	if sameEpisode(from, to, index) {
		return index
	}
	return -1
}

// A title-only search hit doesn't say where the episode lives. Request the
// full list in this case so a proxy URL isn't issued for the wrong slot.
func sourceLookupIndex(from, to searchResult, index int) int {
	if !from.short && len(to.EpisodeTitles) == 0 && numberedEpisode(episodeLabelForMatch(from, index)) != "" {
		return -1
	}
	return sourceEpisodeIndex(from, to, index)
}

// A route describes one episode, not every unnamed entry in the list.
// Label-only comparisons without a provider list intentionally have no slot.
func (item *searchResult) routeLabel(index int) string {
	if index < 0 {
		return ""
	}
	if item.routeEpisodeSlot == index+1 || (item.routeEpisodeSlot == 0 && len(item.Episodes) == 0) {
		return item.routeEpisode
	}
	return ""
}

func episodeLabelForMatch(item searchResult, index int) string {
	if index >= 0 && index < len(item.EpisodeTitles) {
		return firstNonempty(item.EpisodeTitles[index], item.routeLabel(index))
	}
	return item.routeLabel(index)
}

func androidSourceCandidates(original searchResult, index int, items []searchResult) []searchResult {
	return rankedSourceCandidates(original, index, items, false)
}

func rankedSourceCandidates(original searchResult, index int, items []searchResult, firstVisible bool) []searchResult {
	if index < 0 || !identifiable(original) {
		return nil
	}
	var ranked []searchResult
	seen := map[string]bool{}
	for _, v := range items {
		key := detailPath(v.Source, v.ID)
		if strings.TrimSpace(v.Source) == "" || v.Source == "directplay" || v.live || v.Source == original.Source ||
			strings.TrimSpace(v.ID) == "" || seen[key] || !compatibleTitle(original, v) {
			continue
		}
		if !firstVisible {
			target := sourceEpisodeIndex(original, v, index)
			if (len(v.Episodes) > 0 && !hasPlaybackEpisode(v, target)) || (len(v.EpisodeTitles) > 0 && target < 0) {
				continue
			}
		}
		seen[key] = true
		ranked = append(ranked, v)
	}
	slices.SortStableFunc(ranked, func(a, b searchResult) int {
		return cmp.Or(cmp.Compare(b.Weight, a.Weight), cmp.Compare(searchSource(a), searchSource(b)), cmp.Compare(a.Source, b.Source), cmp.Compare(a.ID, b.ID))
	})
	return ranked
}

func androidManualSources(original searchResult, index int, items []searchResult) []searchResult {
	return slices.DeleteFunc(androidSourceCandidates(original, index, items), func(v searchResult) bool {
		return !hasPlaybackEpisode(v, sourceEpisodeIndex(original, v, index)) || !sameAndroidTitle(original, v)
	})
}

func (c androidPlayback) guardSeek() bool {
	return c.offline || c.recovery != nil
}

func (c androidPlayback) waitingForDuration(resume int64, duration time.Duration) bool {
	return duration <= 0 && (c.quality != nil && c.quality.position > 0 ||
		c.guardSeek() && (resume > 0 || c.recovery != nil && c.recovery.pendingSeek != nil))
}

// On local TS files MediaPlayer may report seek completion at zero followed
// immediately by EOF when no later keyframe exists. Paused seeks may
// instead report the requested time until playback resumes.
type offlineTailSeek struct {
	earlyResume bool
	resetAt     time.Time
	pausedAt    time.Duration
	resumeUntil time.Time
	retryFrom   time.Duration
}

const (
	// Allow half a second of margin for the duration reported by the extractor.
	offlineTailLimit  = 10500 * time.Millisecond
	offlineFirstRetry = 2500 * time.Millisecond
	// MediaPlayer can report a few milliseconds instead of exactly zero.
	offlineResetWindow = 50 * time.Millisecond
)

// If the last retry would land within the first seek interval, use the
// start instead. Short TS clips may have no other keyframe. Keep longer
// videos bounded and use the same range for detection and recovery.
func offlineTailSpan(duration time.Duration) time.Duration {
	if duration <= offlineTailLimit+offlineFirstRetry {
		return duration
	}
	return offlineTailLimit
}

// For an offline seek within the decoder's reset window, seeking to zero
// reliably restarts the clip even when it has only one keyframe.
func offlineSeekTarget(to, duration time.Duration) time.Duration {
	if to > 0 && to <= offlineResetWindow && to < duration {
		return 0
	}
	return to
}

// A clip with a single keyframe may have no seekable point after the
// beginning. Only allow restarting longer clips for an early saved resume.
func newOfflineTailSeek(target time.Duration, resume bool) offlineTailSeek {
	return offlineTailSeek{earlyResume: resume && target >= time.Second && target <= offlineFirstRetry}
}

// A near-zero callback is within the normal one-second landing tolerance,
// but may immediately be followed by a false EOF. Wait for the next tick.
func (s *offlineTailSeek) landed(position, target time.Duration, resume bool) bool {
	return s.resetAt.IsZero() && androidSeekLanded(position, target, resume)
}

// While paused, MediaPlayer can acknowledge the exact target without
// decoding any frames. The failed seek only becomes visible on Play.
func (s *offlineTailSeek) pausedLanding(current platformVideoState, target, duration time.Duration) {
	if current.Ready && !current.Ended && !current.Playing && current.Error == "" &&
		target > offlineResetWindow && target < duration && duration-target <= offlineTailSpan(duration) &&
		current.Position == target.Truncate(time.Millisecond) {
		s.pausedAt = current.Position
	}
}

func (s *offlineTailSeek) resume(now time.Time, current platformVideoState, duration time.Duration) {
	if s.pausedAt == 0 {
		return
	}
	at := s.pausedAt
	s.pausedAt = 0
	if !current.Playing && !current.Ended && current.Position == at && at < duration {
		s.watchPlay(now, at, duration)
	}
}

// Each retry also calls Play. It can acknowledge a position before the
// decoder jumps back to zero. Never cover a real completion at up to 3x.
func (s *offlineTailSeek) watchPlay(now time.Time, at, duration time.Duration) {
	if at > offlineResetWindow && at < duration {
		s.resumeUntil = now.Add(min(150*time.Millisecond, (duration-at)/4))
	}
}

func (s *offlineTailSeek) retryNeeded(now time.Time, pending bool, current platformVideoState, target, duration time.Duration) bool {
	if pending {
		return s.missed(now, current, target, duration)
	}
	if s.resumeUntil.IsZero() {
		return false
	}
	reset := current.Position >= 0 && current.Position <= offlineResetWindow
	valid := now.Before(s.resumeUntil) && current.Ready && current.Error == ""
	// mygo emits a state immediately after Play, before MediaPlayer
	// decodes the first frame. An unchanged position is not progress.
	if valid && !current.Ended && (reset || current.Position == target.Truncate(time.Millisecond)) {
		return false
	}
	s.resumeUntil = time.Time{}
	return valid && current.Ended && reset
}

func (s *offlineTailSeek) missed(now time.Time, current platformVideoState, target, duration time.Duration) bool {
	reset := s.resetAt
	s.resetAt = time.Time{}
	if !current.Ready || current.Error != "" || target <= offlineResetWindow || target >= duration ||
		(!s.earlyResume && duration-target > offlineTailSpan(duration)) || current.Position < 0 || current.Position > offlineResetWindow {
		return false
	}
	if !current.Ended {
		s.resetAt = now
		return false
	}
	return !reset.IsZero() && now.Sub(reset) <= min(500*time.Millisecond, (duration-target)/4)
}

// Keep each retry strictly earlier, even if the file is shorter than a GOP.
func (s *offlineTailSeek) fallback(target, duration time.Duration) (time.Duration, bool) {
	if s.earlyResume && target > 0 {
		*s = offlineTailSeek{retryFrom: target}
		return 0, true
	}
	for _, lead := range []time.Duration{offlineFirstRetry, 5500 * time.Millisecond, offlineTailSpan(duration)} {
		if to := max(0, duration-lead); to < target {
			*s = offlineTailSeek{retryFrom: max(s.retryFrom, target)}
			return to, true
		}
	}
	return 0, false
}

// Some decoders reset position to zero at EOF. A pending seek to an earlier
// point must not accept an end notification from the previous position.
func resolveAndroidSeekEnd(current platformVideoState, target, durationAtSeek time.Duration) (platformVideoState, bool) {
	if current.Duration <= 0 && durationAtSeek > 0 {
		current.Duration = durationAtSeek
	}
	if current.Duration > 0 {
		return current, target >= current.Duration || (target > 0 && androidSeekLanded(current.Duration, target, true))
	}
	return current, target > 0 && androidSeekLanded(current.Position, target, true)
}

// A tick outside this window cannot acknowledge the latest seek, even if
// the old position is moving. Zero is valid only for an explicit restart.
func androidSeekLanded(position, target time.Duration, resume bool) bool {
	delta := position - target
	return !(resume && position <= 0) && delta >= -time.Second && delta <= 2*time.Second
}

// A deliberate seek, including a restart at zero, takes precedence over
// the saved position and automatic intro skip when a new player mounts.
func (c androidPlayback) initialSeek(resume int64, intro, duration time.Duration) (time.Duration, bool) {
	if c.vodSkip != nil && !c.offline && (c.recovery == nil || c.recovery.pendingSeek == nil) {
		at := time.Duration(resume) * time.Second
		if c.quality != nil && c.quality.position > 0 {
			at = c.quality.position
		}
		// tvApplyStart rechecks a saved position against the new cut.
		if at > 0 && at >= duration-time.Second {
			at = 0
		}
		if at > 0 || duration <= intro+15*time.Second || c.recovery != nil && c.recovery.manualTarget != nil {
			return at, false
		}
		return intro, false
	}
	if c.quality != nil && c.quality.position > 0 && (c.recovery == nil || c.recovery.pendingSeek == nil) {
		// A quality change continues the same viewing session, even if the
		// viewer has gone back into the intro. Never seek beyond a shorter cut.
		if c.quality.position >= duration {
			return max(0, duration-time.Second), false
		}
		return c.quality.position, false
	}
	return c.recovery.initialSeek(resume, intro, duration)
}

func (h *androidRecoveryHooks) initialSeek(resume int64, intro, duration time.Duration) (time.Duration, bool) {
	if h != nil && h.pendingSeek != nil {
		target := *h.pendingSeek
		if target > duration || (target == duration && h.manualDuration > duration) {
			// A shorter rendition must not accidentally trigger auto-next.
			return max(0, duration-time.Second), true
		}
		return max(0, target), true
	}
	to := time.Duration(min(resume, int64(duration/time.Second))) * time.Second
	if h != nil && resume >= int64(duration/time.Second) && resume > 0 {
		to = max(0, duration-time.Second)
	}
	if intro > to && intro < duration && (h == nil || h.manualTarget == nil || *h.manualTarget >= intro) {
		to = intro
	}
	return to, false
}

func (h *androidRecoveryHooks) switchPosition(last int64) int64 {
	if h != nil && h.pendingSeek != nil {
		return int64(*h.pendingSeek / time.Second)
	}
	return last
}

func (h *androidRecoveryHooks) requestManualSeek(target, duration time.Duration) {
	h.pendingSeek = &target
	h.manualTarget = &target
	h.manualDuration = duration
}

// Keep an explicitly selected outro visible. A rendition can have a slightly
// different duration, so honor the choice on either side of a quality switch.
func (h *androidRecoveryHooks) effectiveOutro(outro, duration time.Duration) time.Duration {
	if h == nil || h.manualTarget == nil || outro <= 0 {
		return outro
	}
	inside := func(end time.Duration) bool {
		return end > outro && *h.manualTarget >= end-outro
	}
	if inside(h.manualDuration) || inside(duration) {
		return 0
	}
	return outro
}
