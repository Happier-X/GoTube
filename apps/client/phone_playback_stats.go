package main

import (
	"fmt"
	"time"

	"github.com/egoist/mygo/ui"
)

// Session-only totals on the UI thread. Do not include title, source or URL,
// and do not persist these counters with the rolling source speed estimates.
type playbackTotals struct {
	lookupFailures, playerFailures      int
	failedWait                          time.Duration
	starts, stalls, switches, recovered int
	totalWait                           time.Duration
	samples                             int
	beforePlayer, playerWait            time.Duration
}

// Count one terminal failure per startup. Manual stops and mid-playback
// interruptions are excluded, as are abandoned and cross-network requests.
func (r *androidRecoverySession) finishFailure(reason string) {
	if !r.special && r.active() && r.allowed() && r.client.canMeasure(r.original, r.startupSince) {
		t := r.client.networkTotals()
		if r.playerSince.IsZero() {
			t.lookupFailures++
		} else {
			t.playerFailures++
		}
		t.failedWait += time.Since(r.startupSince)
	}
	r.finish(reason)
}

func (c *apiClient) networkTotals() *playbackTotals {
	if c.playbackStats == nil {
		c.playbackStats = make(map[string]*playbackTotals)
	}
	kind := c.networkKind
	if kind != "wifi" && kind != "cellular" {
		kind = "other"
	}
	if c.playbackStats[kind] == nil {
		c.playbackStats[kind] = &playbackTotals{}
	}
	return c.playbackStats[kind]
}

func (r *androidRecoverySession) cancelTiming() {
	r.playerSince = time.Time{}
	r.startupSince, r.alternateSince = time.Time{}, time.Time{}
}

// Count only alternates actually handed to the player, not parallel URL
// lookups. Closing the player, changing transport or pausing discards a sample.
func (r *androidRecoverySession) completeAlternate(success bool) {
	since := r.alternateSince
	r.alternateSince = time.Time{}
	if since.IsZero() || r.special || !r.client.canMeasure(r.original, since) {
		return
	}
	totals := r.client.networkTotals()
	totals.switches++
	if success {
		totals.recovered++
	}
}

func (r *androidRecoverySession) recordPlayback() {
	defer func() { r.playerSince = time.Time{} }()
	r.completeAlternate(true)
	since := r.startupSince
	r.startupSince = time.Time{}
	if r.special || !r.client.canMeasure(r.original, since) {
		return
	}
	// This clock includes lookup, automatic retries, and resume positioning.
	// A later mid-episode recovery must not count as another launch.
	elapsed := time.Since(since)
	if elapsed > 0 {
		totals := r.client.networkTotals()
		totals.starts++
		totals.totalWait += elapsed
		if r.playerSince.After(since) && r.playerSince.Sub(since) <= elapsed {
			totals.samples++
			totals.beforePlayer += r.playerSince.Sub(since)
			totals.playerWait += elapsed - r.playerSince.Sub(since)
		}
	}
}

func (t playbackTotals) startupText() string {
	if t.starts == 0 {
		return "尚无起播记录"
	}
	return fmt.Sprintf("平均起播 %.2f 秒 · %d 次", t.totalWait.Seconds()/float64(t.starts), t.starts)
}

func (t playbackTotals) switchText() string {
	if t.switches == 0 {
		return "尚未自动换源"
	}
	return fmt.Sprintf("自动换源成功 %d/%d 次 · %.0f%%", t.recovered, t.switches, 100*float64(t.recovered)/float64(t.switches))
}

func (c *apiClient) playbackStatsPanel() {
	open := ui.NewSignal(false)
	ui.Button("播放统计").Style(touchStyle).OnClick(func() { open.Set(!open.Peek()) })
	ui.Show(open, func() {
		ui.Text("本次登录期间的普通点播统计，仅保存在本机内存中。").Style(mutedStyle)
		if len(c.playbackStats) == 0 {
			ui.Text("暂无播放数据").Style(mutedStyle)
			return
		}
		for _, network := range []struct{ kind, label string }{
			{"wifi", "Wi-Fi"}, {"cellular", "移动数据"}, {"other", "其他网络"},
		} {
			if totals := c.playbackStats[network.kind]; totals != nil {
				ui.Text(network.label).Style(titleStyle)
				ui.Text(totals.startupText())
				if n := totals.lookupFailures + totals.playerFailures; n > 0 {
					ui.Text(fmt.Sprintf("起播失败 %d 次 · 平均等待 %.2f 秒", n, totals.failedWait.Seconds()/float64(n)))
					ui.Text(fmt.Sprintf("未获取地址 %d 次 · 已交给播放器 %d 次", totals.lookupFailures, totals.playerFailures)).Style(mutedStyle)
				}
				if totals.samples > 0 {
					n := float64(totals.samples)
					ui.Text(fmt.Sprintf("平均准备片源 %.2f 秒 · 播放器起播 %.2f 秒", totals.beforePlayer.Seconds()/n, totals.playerWait.Seconds()/n)).Style(mutedStyle)
				}
				ui.Text(fmt.Sprintf("卡顿 %d 次", totals.stalls))
				ui.Text(totals.switchText())
			}
		}
		ui.Text("起播从请求播放算到进度首次前进。连续停滞满 3 秒计一次卡顿。备用源开始播放才算换源成功。").Style(mutedStyle)
	})
}
