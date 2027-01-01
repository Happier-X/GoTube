package main

import (
	"fmt"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

const moonAndroidPlugin = "moonandroid"

var androidMediaErrorCode = regexp.MustCompile(`^MediaPlayer error (-?[0-9]{1,10}/-?[0-9]{1,10})$`)

func androidPlaybackFailure(err string) string {
	switch err {
	case "Media3 ERROR_CODE_DECODING_FAILED video_freeze":
		return "视频解码器画面冻结，请降低画质或切换线路。"
	case "Media3 ERROR_CODE_DECODING_FAILED software_decode_lag":
		return "软件解码器持续掉帧，请降低画质或切换线路。"
	}
	if err == "Media3 ERROR_CODE_TIMEOUT" {
		return "解码器响应超时，请重试或切换线路。"
	}
	if strings.HasPrefix(err, "Media3 ERROR_CODE_DECOD") && strings.HasSuffix(err, "音频解码器失败") {
		return "音频解码器不可用，请切换音轨或线路。"
	}
	if strings.HasPrefix(err, "Media3 ERROR_CODE_DECOD") || err == "Media3 first frame timeout" {
		return "解码器未能输出画面，请切换画质或线路。"
	}
	message := "媒体加载或解码失败。请重试，或在「选集 / 换源」中选择无需额外请求头的 HTTPS 片源。"
	// Native exception text can include a URL or a signed query string.
	if match := androidMediaErrorCode.FindStringSubmatch(err); match != nil {
		message += "（MediaPlayer " + match[1] + "）"
	}
	return message
}

type videoState struct {
	Checkpoint bool
	Ready      bool
	Live       bool
	Ended      bool
	PositionMS int64
	DurationMS int64
}

func mediaURLProblem(raw, site string) string {
	raw = strings.TrimSpace(raw)
	if problem := playbackURLProblem(raw); problem != "" {
		return problem
	}
	target, _ := url.Parse(raw)
	base, _ := url.Parse(site)
	// Android preview can play fixtures served by its own adb-reversed
	// site. Never grant other ports, LAN hosts or plugin URLs this trust.
	previewMedia := previewLANHTTP == "1" && target.Scheme == "http" &&
		target.Hostname() == "127.0.0.1" && target.Port() != "" &&
		base != nil && base.User == nil && base.Scheme == target.Scheme && base.Host == target.Host
	if target.Scheme != "https" && !previewMedia && !registeredRelay(raw) {
		return "官方播放器仅支持 HTTPS 媒体地址，请选择 HTTPS 片源。"
	}
	if isSiteVODProxy(target, base) {
		return "官方播放器无法为站点 VOD 代理附加登录凭据或 Referer，请换用可直接访问的 HTTPS 片源。"
	}
	return ""
}

func isSiteVODProxy(target, site *url.URL) bool {
	return target != nil && site != nil && strings.EqualFold(target.Host, site.Host) &&
		(strings.HasPrefix(target.Path, "/api/proxy/vod/") ||
			strings.HasPrefix(target.Path, site.Path+"/api/proxy/vod/"))
}

// Offer the original episode URL only when vodURL wrapped it in the site's
// authenticated proxy. Never unwrap an incoming proxy URL or pass site credentials.
func androidDirectVODFallback(detail *searchResult, index int, source, site string) string {
	target, _ := url.Parse(source)
	base, _ := url.Parse(site)
	if !detail.ProxyMode || !isSiteVODProxy(target, base) {
		return ""
	}
	raw := strings.TrimSpace(detail.Episodes[index])
	original, err := url.Parse(raw)
	if err != nil || original.Scheme != "https" || strings.EqualFold(original.Hostname(), base.Hostname()) ||
		mediaURLProblem(raw, site) != "" || target.Query().Get("url") != raw {
		return ""
	}
	return raw
}

func (a *app) playVideoWithSettings(episode string, position int64, prefs settings, live bool, openPicker func(), chrome androidPlayback, save func(videoState)) {
	episode = strings.TrimSpace(episode)
	if problem := platformMediaURLProblem(episode, a.api.base); problem != "" {
		if runtime.GOOS == "android" {
			a.androidPlaybackProblem(chrome, problem, openPicker, nil)
		} else {
			ui.Text(problem).Style(dangerStyle)
		}
		return
	}
	a.playVerifiedMedia(episode, position, prefs, live, openPicker, chrome, save)
}

// Call only after the network URL policy or the private download catalog has validated the source.
func (a *app) playVerifiedMedia(episode string, position int64, prefs settings, live bool, openPicker func(), chrome androidPlayback, save func(videoState)) {
	if !live && mkvCandidate(episode) && (runtime.GOOS == "windows" || runtime.GOOS == "android") {
		a.mkvPlayer(episode, position, prefs, openPicker, chrome, save)
		return
	}
	a.playResolvedMedia(episode, position, prefs, live, openPicker, chrome, save)
}

func (a *app) playResolvedMedia(episode string, position int64, prefs settings, live bool, openPicker func(), chrome androidPlayback, save func(videoState)) {
	attempt := ui.NewSignal(0)
	var rate *ui.Signal[int]
	if live {
		rate = ui.NewSignal(0)
	} else if chrome.recovery != nil && chrome.recovery.rate != nil {
		rate = chrome.recovery.rate
	} else {
		rate = ui.NewSignal(prefs.speedIndex())
	}

	resume := max(0, position)
	owner := a.pip
	var playback uint64
	if owner != nil {
		owner.playback++
		playback = owner.playback
	}
	if runtime.GOOS != "android" || chrome.picking == nil {
		ui.OnCleanup(func() {
			if owner != nil && (a.pip != owner || owner.playback != playback) {
				return
			}
			if a.exitFullscreen != nil {
				a.exitFullscreen()
			}
		})
	}
	ui.Dynamic(func() {
		attempt.Get()
		a.mountVideo(episode, resume, prefs, live, rate, openPicker, chrome, func() {
			if live && chrome.liveRetry != nil {
				chrome.liveRetry()
				return
			}
			if chrome.vodSkip != nil && chrome.vodSkip.retry != nil {
				chrome.vodSkip.retry()
				return
			}
			attempt.Set(attempt.Peek() + 1)
		}, func(current videoState) {
			if current.Ready && !current.Live && current.DurationMS > 0 {
				resume = current.PositionMS / 1000
			}
			save(current)
		})
	})
}

func (chrome androidPlayback) canRecoverStart(active bool) bool {
	return active && (chrome.quality == nil || chrome.quality.play.Peek()) &&
		(chrome.picking == nil || !chrome.picking.Peek())
}

func (a *app) mountVideo(episode string, resume int64, prefs settings, live bool, rate *ui.Signal[int], openPicker func(), chrome androidPlayback, retry func(), save func(videoState)) {
	var player *platformPlayer
	var err error
	var prepared platformVideoState
	p := chrome.prepared
	if chrome.recovery != nil && chrome.recovery.prepared != nil {
		p = chrome.recovery.prepared
		chrome.recovery.prepared = nil
	}
	if p != nil && p.player != nil {
		if p.media == episode && p.state.Error == "" {
			player, prepared = p.player, p.state
			p.player = nil
		} else {
			p.release()
		}
	}
	if player == nil {
		player, err = newPlatformPlayer(a.win, episode, chrome.vodSkip != nil || chrome.boxMedia, live)
	}
	if err != nil {
		if live && chrome.liveFailed != nil {
			ui.Current().Post(chrome.liveFailed)
			return
		}
		if chrome.recovery != nil {
			// A retry or quality selection can replace this view before
			// its queued failure reaches the UI thread.
			disposed := false
			ui.OnCleanup(func() { disposed = true })
			a.win.Update(func() {
				if !disposed {
					chrome.recovery.fail("内嵌播放不可用", chrome.canRecoverStart(a.playbackActive()))
				}
			})
		}
		if runtime.GOOS == "android" {
			a.androidPlaybackProblem(chrome, "内嵌播放不可用", openPicker, retry)
			return
		}
		ui.Text("内嵌播放不可用").Style(dangerStyle)
		ui.Button("重试播放").Style(touchStyle).OnClick(retry)
		return
	}
	var attachBuffer func()
	if runtime.GOOS == "android" && (chrome.render != nil || !live && (chrome.recovery != nil || chrome.buffer != nil)) {
		chrome.buffered, attachBuffer = watchVideoBuffer(chrome.render, live)
	}
	state := ui.NewSignal(platformVideoState{})
	updateShape := a.trackFullscreenVideo()
	problem := ui.NewSignal("")
	progress := ui.NewSignal(0.0)
	wantPlay := chrome.playIntent()
	scrubbing := ui.NewSignal(false)
	active := a.playbackActive()
	closed := false
	var last videoState
	var seekTimer *time.Timer
	var seekTarget, durationAtSeek time.Duration
	var tailSeek offlineTailSeek
	guardOfflineTail := chrome.offline && runtime.GOOS == "android"
	var seekDeadline time.Time
	var seekRevision int
	var rateDirty = rate.Peek() != 0
	firstPlay, outroHandled := true, false
	var confirmingResume bool
	vod := chrome.vodSkip != nil && !chrome.offline && !live
	stall := androidPlaybackStall{since: time.Now(), buffered: -1, vod: vod}
	buffered := func() int {
		if chrome.buffered != nil {
			return chrome.buffered.Peek()
		}
		return -1
	}
	interrupt := func() {
		stall.reset(time.Now(), state.Peek().Position, buffered())
		if chrome.recovery != nil {
			// Never charge a pause or time in the background to the source.
			chrome.recovery.started = nil
			if chrome.recovery.interrupted != nil {
				chrome.recovery.interrupted()
			}
			chrome.recovery.quiet()
		}
	}
	if chrome.recovery != nil || chrome.buffer != nil {
		ui.Watch(func() bool {
			return scrubbing.Get() || !wantPlay.Get() || (chrome.picking != nil && chrome.picking.Get())
		}, func(blocked, wasBlocked bool) {
			// End-of-stream also clears wantPlay. Keep the prepared player
			// until the queued automatic episode selection can take ownership.
			if blocked && !(prefs.AutoNext && state.Peek().Ended) {
				chrome.buffer.drop()
			}
			if blocked || wasBlocked {
				interrupt()
			}
		})
	}
	outro := time.Duration(prefs.OutroSeconds) * time.Second
	skipReady := chrome.recovery == nil || chrome.recovery.skip == nil

	checkpoint := func() {
		last.Checkpoint = true
		save(last)
	}
	var focusHeldBack, managesFocus bool
	if audio, ok := any(player).(interface {
		watchAudioFocus(func(heldBack, stopped bool)) bool
	}); ok {
		managesFocus = audio.watchAudioFocus(func(heldBack, stopped bool) {
			if closed {
				return
			}
			focusHeldBack = heldBack
			if stopped {
				wantPlay.Set(false)
				checkpoint()
			}
			interrupt()
		})
	}
	applyPlay := func() {
		current := state.Peek()
		// Media3 can still be waiting for focus while silent or rebuilding.
		if managesFocus && (!skipReady || !active || !wantPlay.Peek() || problem.Peek() != "") {
			player.Pause()
			return
		}
		if current.Ready && problem.Peek() == "" {
			if skipReady && active && wantPlay.Peek() {
				if guardOfflineTail {
					tailSeek.resume(time.Now(), current, durationAtSeek)
				}
				player.Play()
			} else if current.Playing || player.mediaBuffer().waiting {
				player.Pause()
			}
		}
	}
	if chrome.quality != nil {
		chrome.quality.pauseLocal = func() {
			if closed || !wantPlay.Peek() {
				return
			}
			wantPlay.Set(false)
			applyPlay()
			checkpoint()
		}
		ui.OnCleanup(func() { chrome.quality.pauseLocal = nil })
	}
	// Preparing a player does not start playback. Wait for both inputs
	// before Play so an intro or a resume seek is never applied late.
	if !skipReady {
		chrome.recovery.onSkipReady(func(config *skipConfig) {
			if closed {
				return
			}
			prefs = applyVideoSkip(prefs, config)
			outro = time.Duration(prefs.OutroSeconds) * time.Second
			skipReady = true
			applyPlay()
		})
	}
	// 常亮只跟"前台、仍要播放、未播完、未出错、没在选集/换源"的意图走，
	// 缓冲与等待就绪期间同样算作要播；暂停、播完、失败、后台和离页都归还。
	screenOwner := a.screen.claim()
	keepAwake := func() {
		if !a.pipVisible() && active && mygo.App.IsActive() && wantPlay.Get() && !state.Get().Ended &&
			problem.Get() == "" && (chrome.picking == nil || !chrome.picking.Get()) {
			a.screen.hold(screenOwner, screenAwakeReason)
			return
		}
		a.screen.drop(screenOwner)
	}
	ui.Effect(keepAwake)
	offActive := mygo.App.OnDidBecomeActive(func() {
		active = true
		interrupt()
		applyPlay()
		keepAwake()
	})
	var cancelMotion func()
	chrome.onBackground = func(fn func()) { cancelMotion = fn }
	chrome.gestures = prefs.Gestures
	boostRate := pictureBoostRate(chrome.short)
	boosted := false
	chrome.boost = func(on bool) {
		if closed || boosted == on {
			return
		}
		boosted = on
		if !active || !state.Peek().Playing || !wantPlay.Peek() {
			rateDirty = true
			return
		}
		if on {
			player.SetRate(boostRate)
		} else {
			player.SetRate(playbackRates[rate.Peek()])
		}
	}
	if a.pip != nil {
		ui.Watch(a.pip.shown.Get, func(on, _ bool) {
			if closed {
				return
			}
			active = a.playbackActive()
			chrome.buffer.drop()
			if !on && a.pip.stopped {
				wantPlay.Set(false)
			}
			if !active {
				interrupt()
				checkpoint()
			}
			applyPlay()
			keepAwake()
		})
	}
	offInactive := mygo.App.OnDidResignActive(func() {
		active = a.inPip()
		interrupt()
		chrome.buffer.drop()
		if cancelMotion != nil {
			cancelMotion()
		}
		applyPlay()
		keepAwake()
		checkpoint()
	})
	issueSeek := func(to, duration time.Duration) {
		if guardOfflineTail {
			to = offlineSeekTarget(to, duration)
		}
		if to != state.Peek().Duration {
			chrome.buffer.drop()
		}
		seekTarget = to
		durationAtSeek = duration
		stall.since = time.Now()
		stall.canReport = false
		seekDeadline = stall.since.Add(androidSeekLimit)
		player.Seek(to)
	}
	seek := func(to time.Duration) {
		tailSeek = newOfflineTailSeek(to, guardOfflineTail && confirmingResume)
		issueSeek(to, state.Peek().Duration)
	}
	eligible := func() bool {
		return !focusHeldBack && active && a.playbackActive() && wantPlay.Peek() && !state.Peek().Ended &&
			!scrubbing.Peek() && (chrome.picking == nil || !chrome.picking.Peek())
	}
	fail := func(reason string) {
		checkpoint()
		problem.Set(reason)
		if chrome.recovery != nil {
			chrome.recovery.fail(reason, eligible())
		}
	}
	// beta.8 can fail setDataSource without emitting state. On Android VOD,
	// track actual position advancement too: Ready alone does not mean it played.
	var startup *time.Timer
	watchLive := live && chrome.boxMedia
	liveStarted := false
	recoverLive := func(reason string) bool {
		switch {
		case liveStarted && chrome.liveReconnect != nil && !strings.Contains(reason, "解码器"):
			chrome.liveReconnect()
		case chrome.liveFailed != nil:
			chrome.liveFailed()
		default:
			return false
		}
		return true
	}
	if chrome.recovery != nil {
		var check func()
		check = func() {
			startup = time.AfterFunc(time.Second, func() {
				a.win.Update(func() {
					if closed || problem.Peek() != "" {
						return
					}
					current := state.Peek()
					now := time.Now()
					if chrome.buffer != nil && now.Sub(stall.since) > 2*time.Second {
						chrome.buffer.drop()
					}
					if !eligible() {
						stall.reset(now, current.Position, buffered())
					} else {
						if now.Sub(stall.since) >= androidWarmAfter {
							chrome.recovery.watch(stall.since)
						}
						warm, reason := stall.checkMedia(now, current, !seekDeadline.IsZero(), buffered(), player.mediaBuffer())
						if chrome.recovery.stalled != nil && stall.reportStall(now, current.Ready, !seekDeadline.IsZero()) {
							chrome.recovery.stalled(stall.since)
						}
						if reason != "" {
							fail(reason)
							return
						}
						if warm {
							chrome.recovery.warm()
						}
					}
					check()
				})
			})
		}
		check()
	} else if watchLive {
		var checkLive func()
		checkLive = func() {
			startup = time.AfterFunc(time.Second, func() {
				a.win.Update(func() {
					if closed || problem.Peek() != "" {
						return
					}
					now, current := time.Now(), state.Peek()
					if !eligible() || current.Playing {
						stall.reset(now, current.Position, -1)
					} else {
						reason := ""
						if liveStarted {
							reason = stall.data.observe(now, current.Position, player.mediaBuffer())
						}
						if reason == "" && now.Sub(stall.since) >= 25*time.Second {
							reason = "直播连接超时，请重试或换线。"
						}
						if reason != "" {
							if !recoverLive(reason) {
								problem.Set(reason)
							}
							return
						}
					}
					checkLive()
				})
			})
		}
		checkLive()
	} else {
		startup = time.AfterFunc(25*time.Second, func() {
			a.win.Update(func() {
				if !closed && !state.Peek().Ready && problem.Peek() == "" {
					problem.Set("等待媒体就绪超时，请重试或换源。")
					if chrome.liveFailed != nil && eligible() {
						chrome.liveFailed()
					}
				}
			})
		})
	}
	if chrome.follow != nil {
		follow := func(v roomVideo) {
			wantPlay.Set(v.Playing)
			cur := state.Peek()
			if !cur.Ready {
				return
			}
			if v.Time >= 0 && v.Time < 86400 {
				target := time.Duration(v.Time * float64(time.Second))
				if target < cur.Duration && (target > cur.Position+2*time.Second || target+2*time.Second < cur.Position) {
					seek(target)
				}
			}
			if v.Playing && active && v.Rate >= .5 && v.Rate <= 3 {
				player.SetRate(v.Rate)
			}
			applyPlay()
		}

		ui.Watch(chrome.follow.Get, func(v, _ roomVideo) { follow(v) })
		ui.Watch(func() bool { return state.Get().Ready }, func(ok, _ bool) {
			if ok {
				follow(chrome.follow.Peek())
			}
		})
	}
	restoreAudio := player.audioRestore(chrome.recorder)
	if h := chrome.recovery; h != nil && h.qualityFloor != 0 {
		if target, ok := any(player).(interface {
			textTarget() (int, func(string, any))
		}); ok {
			if _, send := target.textTarget(); send != nil {
				send("qualityFloor", h.qualityFloor)
			}
		}
	}
	attachText := bindBoxText(player, &chrome)
	receive := func(current platformVideoState) {
		if closed || problem.Peek() != "" {
			return
		}
		if guardOfflineTail && tailSeek.retryNeeded(time.Now(), !seekDeadline.IsZero(), current, seekTarget, durationAtSeek) {
			// Do not save this false EOF as a completed download. Keep the
			// original duration so retries remain bounded across decoder ticks.
			to, ok := tailSeek.fallback(seekTarget, durationAtSeek)
			if !ok {
				problem.Set("无法定位到视频结尾，请重试或从更早的位置播放。")
				return
			}
			issueSeek(to, durationAtSeek)
			if active && wantPlay.Peek() {
				tailSeek.watchPlay(time.Now(), to, durationAtSeek)
			}
			applyPlay()
			return
		}
		// Do this before publishing Ended: it stops the seek watchdog and can
		// trigger auto-next even if a later progress callback is discarded.
		if vod && current.Error == "" {
			// Discard late ticks from an already finished decoder until replay.
			if state.Peek().Ended && !wantPlay.Peek() && seekDeadline.IsZero() {
				return
			}
			if current.Ended && (!active || !a.playbackActive() || !wantPlay.Peek() || chrome.picking != nil && chrome.picking.Peek()) {
				return
			}
			if !firstPlay && seekDeadline.IsZero() && eligible() && vodAtEnd(current) {
				current.Ended, current.Playing = true, false
				player.Pause()
			}
		}
		if chrome.guardSeek() && current.Error == "" && current.Ended && !seekDeadline.IsZero() {
			var matches bool
			current, matches = resolveAndroidSeekEnd(current, seekTarget, durationAtSeek)
			if !matches {
				return
			}
		}
		previous := state.Peek()
		updateShape(current)
		state.Set(current)
		if watchLive && active && wantPlay.Peek() {
			if current.Error != "" || current.Ended {
				reason := current.Error
				if strings.HasPrefix(reason, "Media3 ERROR_CODE_DECOD") || reason == "decode-error" || strings.HasSuffix(reason, "-unsupported") || reason == "Media3 ERROR_CODE_TIMEOUT" || reason == "Media3 ERROR_CODE_BEHIND_LIVE_WINDOW" {
					reason = decoderStalled
				}
				if recoverLive(reason) {
					startup.Stop()
					return
				}
				if current.Ended && current.Error == "" && chrome.liveRetry != nil {
					startup.Stop()
					wantPlay.Set(false)
					problem.Set("直播已断开，请重试或换线。")
					return
				}
			} else if current.Playing && current.Position > 0 {
				liveStarted = true
			}
		}

		if current.Error != "" {
			startup.Stop()
			if chrome.recovery == nil {
				checkpoint()
			}
			if runtime.GOOS == "windows" {
				if chrome.tryOtherAudio != nil && chrome.tryOtherAudio(current.Error) {
					return
				}
				reason := desktopFailure(current.Error, chrome.hevcVideo, chrome.dolbyUnavailable)
				if chrome.recovery != nil {
					fail(reason)
				} else {
					problem.Set(reason)
				}
			} else if runtime.GOOS == "android" {
				if chrome.recovery != nil {
					if lines, ok := vodFailedLines(current.Error); ok && eligible() && chrome.recovery.stepDown != nil {
						checkpoint()
						if chrome.recovery.stepDown(lines) {
							return
						}
					}
					fail(androidPlaybackFailure(current.Error))
				} else {
					problem.Set(androidPlaybackFailure(current.Error))
				}
			} else {
				problem.Set("媒体加载或解码失败，请重试，或选择无需额外请求头的 HTTPS 片源。")
			}
			return
		}
		if !current.Ready {
			return
		}
		if !previous.Ready {
			if attachText != nil {
				attachText()
				attachText = nil
			}
			if restoreAudio != nil {
				restoreAudio()
				restoreAudio = nil
			}
			if attachBuffer != nil {
				attachBuffer()
				attachBuffer = nil
			}
			if chrome.recovery != nil {
				stall.ready(time.Now(), current.Position, buffered(), !seekDeadline.IsZero())
			}
			if chrome.recovery == nil && !watchLive {
				startup.Stop()
			}
			applyPlay()
		}
		if current.Ended {
			wantPlay.Set(false)
		}
		if current.Playing && (!skipReady || !active || !wantPlay.Peek()) {
			player.Pause()
		}
		playing := current.Playing && skipReady && active && wantPlay.Peek()
		if playing && rateDirty {
			player.SetRate(playbackRates[rate.Peek()])
			rateDirty = false
		}
		// A paused quality replacement never emits a playing tick. Seek
		// once prepared so the preview and the next Play start in place.
		pausedQuality := chrome.quality != nil && !wantPlay.Peek() && skipReady && active && !current.Ended && current.Duration > 0
		if firstPlay && (playing || pausedQuality) {
			if chrome.waitingForDuration(resume, current.Duration) {
				return
			}
			firstPlay = false
			if !live && current.Duration > 0 {
				intro := time.Duration(prefs.IntroSeconds) * time.Second
				if chrome.vodSkip != nil && !vod && (resume > 0 || current.Duration <= intro+15*time.Second) {
					intro = 0
				}
				to, manual := chrome.initialSeek(resume, intro, current.Duration)
				if manual || (to > 0 && to < current.Duration) {
					progress.Set(float64(to) / float64(current.Duration))
					confirmingResume = chrome.guardSeek() && !manual
					seek(to)
					return
				}
			}
		}
		if firstPlay && !(vod && current.Ended) {
			return
		}

		seekComplete := false
		if !seekDeadline.IsZero() {
			// Seek callbacks and ticks can arrive out of order. Only accept
			// the position close to the latest requested target.
			seekComplete = tailSeek.landed(current.Position, seekTarget, confirmingResume)
			if chrome.recovery != nil && !current.Ended && !seekComplete {
				// Keep the target armed. The watchdog handles a missing landing,
				// even if the decoder keeps sending ticks from the old position.
				return
			}
			if !seekComplete && !current.Ended && (!current.Playing || time.Now().Before(seekDeadline)) {
				return
			}
			seekDeadline = time.Time{}
			if guardOfflineTail && seekComplete && !wantPlay.Peek() {
				tailSeek.pausedLanding(current, seekTarget, durationAtSeek)
			}
		}
		if !live && current.Duration > 0 && seekTimer == nil && !scrubbing.Peek() {
			progress.Set(float64(clampVideoPosition(current.Position, current.Duration)) / float64(current.Duration))
		}
		confirmingResume = false
		// Pause and cleanup flush last as an explicit checkpoint. Keep
		// preview ticks and delayed pre-seek positions out of it.
		commit := seekComplete || current.Ended
		if chrome.offline {
			var accepted bool
			accepted, commit = tailSeek.progress(last, current, scrubbing.Peek(), seekComplete)
			if !accepted {
				return
			}
		}
		if chrome.recovery != nil {
			if seekComplete || current.Ended {
				chrome.recovery.pendingSeek = nil
			}
			if seekComplete {
				stall.reset(time.Now(), current.Position, buffered())
			} else if eligible() && current.Playing && stall.advance(time.Now(), current.Position) {
				if chrome.boxProgress != nil {
					chrome.boxProgress()
				}
				chrome.recovery.advanced()
				chrome.recovery.quiet()
			}
			if !current.Ended && !seekComplete && (current.Position <= 0 || current.Position < stall.position || scrubbing.Peek()) {
				return
			}
		}
		last = videoState{
			Ready: true, Live: live, Ended: current.Ended,
			PositionMS: current.Position.Milliseconds(), DurationMS: current.Duration.Milliseconds(),
			Checkpoint: commit,
		}
		save(last)
		speed := playbackRates[rate.Peek()]
		if boosted {
			speed = boostRate
		}
		skipOutro := chrome.recovery.effectiveOutro(chrome.vodSkip.outro(outro, current.Duration), current.Duration)
		if chrome.buffer != nil && active && !a.inPip() && !closed && !current.Ended && wantPlay.Peek() && !scrubbing.Peek() && (chrome.picking == nil || !chrome.picking.Peek()) {
			if chrome.buffered != nil {
				chrome.buffer.tick(a, current, chrome.buffered.Peek(), speed, skipOutro)
			} else if runtime.GOOS == "windows" {
				sample := player.mediaBuffer()
				until := min(current.Duration, sample.end)
				if sample.waiting {
					until = 0
				}
				chrome.buffer.tickUntil(a, current, 100, speed, skipOutro, until)
			}
		}
		if chrome.publish != nil {
			chrome.publish(current.Position, current.Playing && !current.Ended, speed)
		}
		if !live && current.Playing && !outroHandled && skipOutro > 0 && skipOutro < current.Duration &&
			current.Position >= current.Duration-skipOutro && seekTimer == nil && !scrubbing.Peek() {
			outroHandled = true
			seek(current.Duration)
		}
	}
	userSeek := func(to time.Duration) {
		interrupt()
		confirmingResume = false
		if vod {
			cur := state.Peek()
			var finish bool
			to, finish = vodSeekTarget(cur, to, active && wantPlay.Peek())
			if finish {
				seekDeadline = time.Time{}
				cur.Position, cur.Ended, cur.Playing = cur.Duration, true, false
				player.Pause()
				receive(cur)
				return
			}
		}
		if chrome.guardSeek() {
			firstPlay = false
			outroHandled = false
		}
		if chrome.recovery != nil {
			chrome.recovery.requestManualSeek(to, state.Peek().Duration)
		}
		seek(to)
	}
	if chrome.guardSeek() {
		receive, userSeek = watchAndroidScrubEnd(scrubbing, receive, userSeek, applyPlay)
	}
	toggle := func() {
		replay := state.Peek().Ended
		wantPlay.Set(replay || !wantPlay.Peek())
		if vod && replay {
			userSeek(0)
		}
		if vod || runtime.GOOS == "android" {
			interrupt()
		}
		applyPlay()
		if !wantPlay.Peek() {
			chrome.buffer.drop()
			checkpoint()
		}
	}
	volumeControls := player.bindVolume(a.store)
	chrome.transition.bind(player, func() {
		wantPlay.Set(false)
		player.Pause()
		checkpoint()
	})
	player.OnState(receive)
	if prepared.Ready {
		receive(prepared)
	}
	ui.OnCleanup(func() {
		chrome.buffer.drop()
		closed = true
		startup.Stop()
		if seekTimer != nil {
			seekTimer.Stop()
		}
		offActive()
		offInactive()
		a.screen.drop(screenOwner)
		checkpoint()
		player.Destroy()
	})

	if runtime.GOOS == "android" {
		if !live && !chrome.short && !chrome.readOnly && chrome.follow == nil {
			chrome.seekFrame = phoneSeekReader(episode, prefs.VODProxy)
		}
		a.androidVideoControls(player.view(), chrome, live, state, problem, progress, wantPlay, scrubbing, rate, openPicker, retry,
			toggle,
			func(index int) {
				rate.Set(index)
				rateDirty = true
				if state.Peek().Playing && wantPlay.Peek() && active {
					player.SetRate(playbackRates[index])
					rateDirty = false
				}
			},
			func() {
				if current := state.Peek(); canScrubVideo(live, current, problem.Peek()) {
					userSeek(time.Duration(progress.Peek() * float64(current.Duration)))
				}
			}, prefs.seekSeconds(), func(jump int64) {
				if current := state.Peek(); canScrubVideo(live, current, problem.Peek()) {
					to := androidSeekBy(progress.Peek(), current.Duration, jump)
					progress.Set(float64(to) / float64(current.Duration))
					userSeek(to)
				}
			})
		return
	}

	if chrome.embeddedCaption != nil || chrome.subtitles != nil {
		ui.Effect(func() {
			ms := state.Get().Position.Milliseconds()
			if chrome.subtitleDelay != nil {
				ms -= chrome.subtitleDelay.Get()
			}
			var text string
			if chrome.subtitles != nil && len(chrome.subtitles.Get()) > 0 {
				text = subtitleAt(chrome.subtitles.Get(), ms)
			} else if chrome.embeddedCaption != nil {
				text = chrome.embeddedCaption(ms)
			}
			player.setCaption(text)
		})
	}
	frame := s.Of(s.Width(s.Fill), s.Dynamic(func() s.Attr {
		if a.fullscreen.Get() {
			return s.Of(s.Grow(1), s.MinHeight(0))
		}
		if runtime.GOOS == "windows" {
			return s.Of(s.Grow(1), s.MinHeight(160))
		}
		return s.Of(s.AspectRatio(1.2), s.MaxHeight(360), s.Shrink(1))
	}))
	if chrome.comments != nil {
		ui.Box().Style(frame).Children(func() {
			ui.WebView(player.view()).Style(videoOverlay)
			a.commentLayer(state, chrome, rate)
		})
	} else {
		ui.WebView(player.view()).Style(frame)
	}
	if chrome.vodSkip != nil {
		player.audioTools(chrome.recorder)
	}
	desktopSeek := seek
	if vod {
		desktopSeek = userSeek
	}
	seekable := func() bool { return !live && state.Get().Duration > 0 && problem.Get() == "" }
	ui.Show(seekable, func() {
		ui.Row().Style(rowStyle, s.Padding(4)).Children(func() {
			ui.Slider(progress, 0, 1).Label("播放进度").Style(s.Grow(1), s.MinWidth(80)).OnChange(func() {
				if vod {
					scrubbing.Set(true)
				}
				if seekTimer != nil {
					seekTimer.Stop()
				}
				seekRevision++
				revision := seekRevision
				to := time.Duration(progress.Peek() * float64(state.Peek().Duration))
				seekTimer = time.AfterFunc(180*time.Millisecond, func() {
					a.win.Update(func() {
						if !closed && revision == seekRevision {
							seekTimer = nil
							if problem.Peek() == "" {
								desktopSeek(to)
							}
							scrubbing.Set(false)
						}
					})
				})
			})
			ui.Text(func() string {
				duration := state.Get().Duration
				return clock(int64(progress.Get()*float64(duration)/float64(time.Millisecond))) + " / " + clock(duration.Milliseconds())
			})
		})
	})
	ui.Row().Style(rowStyle, s.Wrap(true), s.Padding(4)).Children(func() {
		ui.Show(func() bool { return state.Get().Ready && problem.Get() == "" }, func() {
			ui.Button(func() string {
				if state.Get().Ended {
					return "重播"
				}
				if wantPlay.Get() {
					return "暂停"
				}
				return "播放"
			}).Style(touchStyle).OnClick(toggle)
			if volumeControls != nil {
				volumeControls()
			}
			if !live {
				ui.Button(func() string { return fmt.Sprintf("%g×", playbackRates[rate.Get()]) }).
					Label("切换播放倍速").Style(touchStyle).OnClick(func() {
					next := playbackRateOrder(false).next(rate.Peek())
					rate.Set(next)
					rateDirty = true
					if state.Peek().Playing && wantPlay.Peek() && active {
						player.SetRate(playbackRates[next])
						rateDirty = false
					}
				})
			}
		})
		ui.Show(seekable, func() {
			step := prefs.seekSeconds()
			for _, jump := range []int64{-step, step} {
				ui.Button(fmt.Sprintf("%+d 秒", jump)).Style(touchStyle).OnClick(func() {
					if seekTimer != nil {
						seekTimer.Stop()
						seekTimer = nil
						seekRevision++
					}
					duration := state.Peek().Duration
					to := clampVideoPosition(time.Duration(progress.Peek()*float64(duration))+time.Duration(jump)*time.Second, duration)
					progress.Set(float64(to) / float64(duration))
					desktopSeek(to)
					scrubbing.Set(false)
				})
			}
		})
		ui.Button(func() string {
			if a.fullscreen.Get() {
				return "退出全屏"
			}
			return "全屏"
		}).Style(touchStyle).OnClick(func() { a.setVideoFullscreen(!a.fullscreen.Peek()) })
		if openPicker != nil {
			ui.Show(a.fullscreen, func() {
				ui.Button("选集 / 换源").Style(touchStyle).OnClick(func() {
					a.setVideoFullscreen(false)
					openPicker()
				})
			})
		}
	})
	ui.Show(func() bool { return !state.Get().Ready && problem.Get() == "" }, func() {
		ui.Text("正在打开媒体…").Style(mutedStyle)
	})
	ui.Show(func() bool { return problem.Get() != "" }, func() {
		ui.Text(problem).Style(dangerStyle)
		ui.Dynamic(func() { desktopCodecHelp(problem.Get()) })
		ui.Button("重试播放").Style(touchStyle).OnClick(retry)
	})
}

func clampVideoPosition(position, duration time.Duration) time.Duration {
	return min(max(0, position), duration)
}

func (a *app) setVideoFullscreen(enabled bool) {
	if a.inPip() {
		// Back or route cleanup supersedes the layout saved on PiP entry.
		a.pip.previousFull = enabled
	}
	if a.fullscreen.Peek() == enabled {
		return
	}
	a.exitFullscreen = nil
	if enabled {
		a.exitFullscreen = func() { a.setVideoFullscreen(false) }
	}
	a.fullscreen.Set(enabled)
	if runtime.GOOS == "windows" && a.win != nil {
		a.win.SetFullScreen(enabled)
	} else if runtime.GOOS == "android" {
		a.syncPhoneFullscreen(enabled)
	}
}

func androidSeekBy(progress float64, duration time.Duration, seconds int64) time.Duration {
	return clampVideoPosition(time.Duration(progress*float64(duration))+time.Duration(seconds)*time.Second, duration)
}
