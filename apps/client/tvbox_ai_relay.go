package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"regexp"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
	"github.com/egoist/mygo"
)

// Accept exactly the per-session progressive stream created by openLiveRelay.
// Android never receives the upstream URL, source headers or ASR credentials.
var subtitleRelayPattern = regexp.MustCompile(`^http://127\.0\.0\.1:[1-9][0-9]{0,4}/gotube-live/[A-Z2-7]{26}/stream$`)

func subtitleRelayURL(raw string) bool { return subtitleRelayPattern.MatchString(raw) }

type subtitleRelay struct {
	url  string
	call func(context.Context, string, int64, int) (subtitleChunk, error)
}

type subtitleChunk struct {
	PCM []byte
	EOF bool
}

func readSubtitleAudio(ctx context.Context, relay string, start int64, frames int) (subtitleChunk, error) {
	var data subtitleChunk
	key := rand.Text()
	plugin := mygo.Native(moonAndroidPlugin)
	err := plugin.Call(ctx, "subtitleAudio", map[string]any{"key": key, "url": relay, "startUs": start, "frames": frames}, &data)
	if ctx.Err() != nil {
		stop, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = plugin.Call(stop, "cancelSubtitleAudio", map[string]any{"key": key}, nil)
	}
	return data, err
}

func (r subtitleRelay) Close() {}

func (r subtitleRelay) Read(ctx context.Context, start, length time.Duration) (media.SubtitlePCM, error) {
	chunk := media.SubtitlePCM{Start: start, End: start}
	const frame = time.Second / media.SubtitleSampleRate
	if err := ctx.Err(); err != nil {
		return chunk, err
	}
	if !subtitleRelayURL(r.url) || start < 0 || length <= 0 || length > 12*time.Second {
		return chunk, errors.New("当前线路不支持 Android 音频提取")
	}
	frames := int((length + frame - 1) / frame)
	data, err := r.call(ctx, r.url, start.Microseconds(), frames)
	if ctx.Err() != nil {
		return chunk, ctx.Err()
	}
	if err != nil || len(data.PCM)%2 != 0 || len(data.PCM) > frames*2 || (!data.EOF && len(data.PCM) != frames*2) {
		return chunk, errors.New("系统无法读取第一条音轨，请切换可定位的直连线路")
	}
	chunk.Samples = make([]int16, len(data.PCM)/2)
	for i := range chunk.Samples {
		chunk.Samples[i] = int16(binary.LittleEndian.Uint16(data.PCM[i*2:]))
	}
	chunk.End = start + time.Duration(len(chunk.Samples))*frame
	if data.EOF {
		return chunk, io.EOF
	}
	return chunk, nil
}
