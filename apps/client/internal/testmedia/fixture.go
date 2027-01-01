// Package testmedia builds synthetic media for playback tests.
package testmedia

import (
	"bytes"
	"context"
	"os/exec"
)

// MKV uses OpenH264 on FFmpeg builds which don't ship libx264.
func MKV(ctx context.Context, ffmpeg, sub, seconds, file string) *exec.Cmd {
	encoders, _ := exec.CommandContext(ctx, ffmpeg, "-hide_banner", "-encoders").Output()
	video := []string{"-c:v", "libx264", "-preset", "ultrafast"}
	if !bytes.Contains(encoders, []byte(" libx264 ")) && bytes.Contains(encoders, []byte(" libopenh264 ")) {
		video = []string{"-c:v", "libopenh264"}
	}
	args := []string{"-v", "error", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=24",
		"-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo", "-i", sub,
		"-map", "0:v", "-map", "1:a", "-map", "1:a", "-map", "2:s", "-t", seconds}
	args = append(args, video...)
	args = append(args, "-g", "48", "-c:a", "aac", "-c:s", "srt", "-metadata:s:a:0", "language=chi", "-metadata:s:a:1", "language=eng", file)
	return exec.CommandContext(ctx, ffmpeg, args...)
}
