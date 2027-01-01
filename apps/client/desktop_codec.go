package main

import (
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo/ui"
)

const (
	hevcMissing  = "当前解码器不支持此 HEVC（H.265）编码配置。请换用 H.264 线路，或检查 HEVC 视频扩展后重试。"
	hevcFailure  = "HEVC（H.265）视频解码器未能输出画面。请尝试 H.264、较低画质或检查 HEVC 视频扩展。"
	dolbyMissing = "当前解码器不支持此 Dolby 音轨（AC-3 / E-AC-3）。请选择 AAC 音轨或其他线路。"
)

func desktopFailure(code string, hevc, dolby bool) string {
	switch code {
	case "hevc-unsupported":
		return hevcMissing
	case "dolby-unsupported":
		return dolbyMissing
	case "decode-error", "codecs-unsupported", "unsupported-source":
		if dolby {
			return dolbyMissing
		}
		if hevc {
			return hevcFailure
		}
		if code == "decode-error" {
			return "解码器未能输出画面，请切换画质或线路。"
		}
		return "当前解码器不支持此媒体格式，请换用 H.264 视频和 AAC 音轨。"
	case "hls-unavailable", "dash-unavailable":
		return "当前 WebView2 无法播放此类媒体流，请更新 WebView2 或切换线路。"
	default:
		return "媒体加载或解码失败，请重试，或换用允许跨域访问的 HTTPS 片源。"
	}
}

func desktopCodecHelp(reason string) {
	if reason != hevcMissing && reason != hevcFailure {
		return
	}
	view := ui.Current()
	failed := ui.NewSignal(false)
	ui.Button("查看 Microsoft Store 的 HEVC 视频扩展").Style(touchStyle).OnClick(func() {
		view.OpenURLThen("https://apps.microsoft.com/detail/9nmzlz57r3t7", func(err error) { failed.Set(err != nil) })
	})
	ui.Show(failed, func() {
		ui.Text("无法打开商店页面，请在 Microsoft Store 搜索 HEVC 视频扩展。").Style(mutedStyle)
	})
}

// A Windows audio decoder may exist even when the active WebView cannot
// append that codec to MediaSource. Try one compatible track per codec.
// A fallback is local to the mounted movie and never updates its preference.
type desktopAudioFallback struct {
	failed map[string]bool
}

func (f *desktopAudioFallback) next(tracks []media.AudioTrack, active uint64, code string) uint64 {
	if code != "dolby-unsupported" && code != "decode-error" && code != "codecs-unsupported" && code != "unsupported-source" {
		return 0
	}
	var current media.AudioTrack
	for _, t := range tracks {
		if t.TrackNum == active {
			current = t
			break
		}
	}
	if current.Codec != "AC-3" && current.Codec != "E-AC-3" {
		return 0
	}
	if f.failed == nil {
		f.failed = make(map[string]bool)
	}
	if f.failed[current.Codec] {
		return 0
	}
	f.failed[current.Codec] = true
	best, score := uint64(0), -1
	for _, t := range tracks {
		if t.TrackNum == 0 || f.failed[t.Codec] {
			continue
		}
		rank := 0
		switch t.Codec {
		case "AAC":
			rank = 8
		case "PCM", "FLAC":
			rank = 4
		case "AC-3", "E-AC-3":
		default:
			continue
		}
		if current.Language != "" && current.Language != "und" && strings.EqualFold(t.Language, current.Language) {
			rank += 2
		}
		if t.Default {
			rank++
		}
		if rank > score {
			best, score = t.TrackNum, rank
		}
	}
	return best
}
