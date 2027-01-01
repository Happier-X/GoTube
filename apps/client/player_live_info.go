package main

import (
	"fmt"
	"regexp"
	"strings"
)

type liveStreamSample struct {
	AtMs, Bytes, BufferMs                                   int64
	DelayMs                                                 *int64
	Playing                                                 bool
	Video, Audio, Decoder                                   string
	Width, Height, VideoBits, AudioBits, SampleHz, Channels int
	Rendered, Dropped                                       *int
	FPS                                                     float64
}

type liveStreamInfo struct {
	liveStreamSample
	download, measuredBits int64
	measuredFPS            float64
}

type liveRateMeter struct {
	samples []liveStreamSample
	info    liveStreamInfo
}

// One sample per second. Keep the sample just before the 12 s boundary
// so a bursty segment download doesn't look like a stalled stream.
func (m *liveRateMeter) add(s liveStreamSample) {
	a := m.samples
	if n := len(a); n > 0 {
		prev := a[n-1]
		if s.AtMs <= prev.AtMs || s.AtMs-prev.AtMs > 12000 || s.Bytes < prev.Bytes || prev.Rendered != nil && (s.Rendered == nil || *s.Rendered < *prev.Rendered) {
			a = a[:0]
		}
	}
	for len(a) > 1 && (s.AtMs-a[1].AtMs >= 12000 || len(a) >= 14) {
		a = a[1:]
	}
	m.samples = append(a, s)
	m.info = liveStreamInfo{liveStreamSample: s, download: -1}
	first := m.samples[0]
	span := s.AtMs - first.AtMs
	if span < 900 {
		return
	}
	delta := s.Bytes - first.Bytes
	m.info.download = delta * 1000 / span
	for _, sample := range m.samples {
		if !sample.Playing {
			return
		}
	}
	// Media received covers elapsed playback plus the change in queued media.
	if media := span + s.BufferMs - first.BufferMs; span >= 4000 && media >= 4000 {
		m.info.measuredBits = delta * 8000 / media
	}
	if s.Rendered != nil && first.Rendered != nil {
		frames := *s.Rendered - *first.Rendered
		if s.Dropped != nil && first.Dropped != nil {
			frames += max(0, *s.Dropped-*first.Dropped)
		}
		m.info.measuredFPS = float64(frames) * 1000 / float64(span)
	}
}

var liveDecoderName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,96}$`)

func liveBytes(n int64) string {
	if n < 0 {
		return "—"
	}
	value := float64(n)
	for _, unit := range []string{"B", "KiB", "MiB", "GiB", "TiB"} {
		if value < 1024 || unit == "TiB" {
			return fmt.Sprintf("%.1f %s", value, unit)
		}
		value /= 1024
	}
	return "—"
}

func liveCodec(mime string) string {
	switch mime {
	case "video/avc":
		return "H.264"
	case "video/hevc":
		return "H.265"
	case "video/av01":
		return "AV1"
	case "video/x-vnd.on2.vp9":
		return "VP9"
	case "video/x-vnd.on2.vp8":
		return "VP8"
	case "video/mpeg2":
		return "MPEG-2"
	case "video/mp4v-es":
		return "MPEG-4"
	case "video/dolby-vision":
		return "Dolby Vision"
	case "audio/mp4a-latm":
		return "AAC"
	case "audio/mpeg":
		return "MP3"
	case "audio/ac3":
		return "AC-3"
	case "audio/eac3":
		return "E-AC-3"
	case "audio/opus":
		return "Opus"
	case "audio/flac":
		return "FLAC"
	}
	return "—"
}

func (i liveStreamInfo) text() string {
	if i.AtMs == 0 {
		return "等待直播数据…"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "累计下载  %s\n下载速率  %s", liveBytes(i.Bytes), liveBytes(i.download))
	if i.download >= 0 {
		b.WriteString("/s")
	}
	if i.measuredBits > 0 {
		fmt.Fprintf(&b, "\n估算总码率  %.0f kb/s", float64(i.measuredBits)/1000)
	}
	fmt.Fprintf(&b, "\n缓冲  %.1f 秒", float64(i.BufferMs)/1000)
	if i.DelayMs != nil && *i.DelayMs >= 0 {
		fmt.Fprintf(&b, "\n直播延迟  %.1f 秒", float64(*i.DelayMs)/1000)
	}
	if i.Video != "" || i.Width > 0 || i.Decoder != "" {
		fmt.Fprintf(&b, "\n\n视频  %s", liveCodec(i.Video))
		if i.Width > 0 && i.Height > 0 {
			fmt.Fprintf(&b, "  %d × %d", i.Width, i.Height)
		}
		if i.FPS > 0 {
			fmt.Fprintf(&b, "\n帧率  %.2f fps", i.FPS)
		} else if i.measuredFPS > 0 {
			fmt.Fprintf(&b, "\n估算帧率  %.1f fps", i.measuredFPS)
		}
		if i.VideoBits > 0 {
			fmt.Fprintf(&b, "\n视频码率  %.0f kb/s", float64(i.VideoBits)/1000)
		}
		if i.Rendered != nil && i.Dropped != nil {
			fmt.Fprintf(&b, "\n已渲染 %d 帧  ·  丢帧 %d", *i.Rendered, *i.Dropped)
		}
		if liveDecoderName.MatchString(i.Decoder) {
			fmt.Fprintf(&b, "\n解码器  %s", i.Decoder)
		}
	}
	if i.Audio != "" || i.SampleHz > 0 {
		fmt.Fprintf(&b, "\n\n音频  %s", liveCodec(i.Audio))
		if i.Channels > 0 {
			fmt.Fprintf(&b, "  %d 声道", i.Channels)
		}
		if i.SampleHz > 0 {
			fmt.Fprintf(&b, "\n采样率  %d Hz", i.SampleHz)
		}
		if i.AudioBits > 0 {
			fmt.Fprintf(&b, "\n音频码率  %.0f kb/s", float64(i.AudioBits)/1000)
		}
	}
	return b.String()
}
