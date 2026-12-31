package aisub

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/media"
)

// Feed the decoder only a scoped GoTube relay. Playback credentials, upstream
// URLs and API keys never appear in the command line.
type relayAudio struct{ program, source string }

func openAudio(ctx context.Context, raw string) (subtitleAudio, error) {
	u, err := url.Parse(raw)
	if runtime.GOOS != "windows" || err != nil || u.Scheme != "http" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil || !strings.HasPrefix(u.Path, "/gotube-live/") {
		return nil, errors.New("当前视频不支持语音识别")
	}
	program, err := exec.LookPath("ffmpeg.exe")
	if err != nil {
		return nil, errors.New("请先安装 FFmpeg 并加入 PATH，重启 GoTube 后重试")
	}
	return relayAudio{program, raw}, ctx.Err()
}
func (a relayAudio) Close() {}
func (a relayAudio) Read(ctx context.Context, start, length time.Duration) (media.SubtitlePCM, error) {
	chunk := media.SubtitlePCM{Start: start, End: start}
	if length <= 0 || length > time.Minute {
		return chunk, io.EOF
	}
	cmd := exec.CommandContext(ctx, a.program, "-nostdin", "-v", "error", "-protocol_whitelist", "http,tcp", "-format_whitelist", "mov,mp4,m4a,3gp,3g2,mj2,matroska,webm,mpegts,hls,aac,mp3,flv", "-ss", fmt.Sprintf("%.6f", start.Seconds()), "-i", a.source, "-t", fmt.Sprintf("%.6f", length.Seconds()), "-map", "0:a:0", "-vn", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
	hideLocalCommand(cmd)
	data, err := cmd.Output()
	if ctx.Err() != nil {
		return chunk, ctx.Err()
	}
	if err != nil {
		return chunk, errors.New("FFmpeg 无法读取音轨，请尝试其他线路")
	}
	chunk.Samples = make([]int16, len(data)/2)
	for i := range chunk.Samples {
		chunk.Samples[i] = int16(binary.LittleEndian.Uint16(data[i*2:]))
	}
	chunk.End = start + time.Duration(len(chunk.Samples))*time.Second/media.SubtitleSampleRate
	if chunk.End < start+length {
		return chunk, io.EOF
	}
	return chunk, nil
}
