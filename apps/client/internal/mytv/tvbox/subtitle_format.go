// Adapted from MyDouyin 224818d0 mode_tvbox_play.go and subtitle_export.go (Apache-2.0).
package tvbox

import (
	"fmt"
	"html"
	"strings"
	"time"
)

// FormatSubtitle serializes plain cues in playback order as UTF-8 WebVTT,
// SubRip or text. Empty output means no usable cues or an unknown format.
func FormatSubtitle(cues []SubtitleCue, format string) string {
	format = strings.ToLower(strings.TrimPrefix(format, "."))
	if format != "vtt" && format != "srt" && format != "txt" {
		return ""
	}
	var out strings.Builder
	separator := "."
	if format == "srt" {
		separator = ","
	}
	stamp := func(d time.Duration) string {
		ms := d.Milliseconds()
		return fmt.Sprintf("%02d:%02d:%02d%s%03d", ms/3600000, ms/60000%60, ms/1000%60, separator, ms%1000)
	}
	n := 0
	for _, cue := range cues {
		if cue.Start < 0 || cue.End.Milliseconds() <= cue.Start.Milliseconds() {
			continue
		}
		var lines []string
		for _, line := range strings.Split(strings.ReplaceAll(cue.Text, "\r", "\n"), "\n") {
			if line = strings.TrimSpace(line); line != "" {
				lines = append(lines, line)
			}
		}
		if len(lines) == 0 {
			continue
		}
		text := strings.Join(lines, "\n")
		if format == "txt" {
			out.WriteString(text + "\n")
			continue
		}
		n++
		if format == "vtt" && n == 1 {
			out.WriteString("WEBVTT\n\n")
		}
		if format == "srt" {
			fmt.Fprintln(&out, n)
		}
		fmt.Fprintf(&out, "%s --> %s\n%s\n\n", stamp(cue.Start), stamp(cue.End), html.EscapeString(text))
	}
	return out.String()
}
