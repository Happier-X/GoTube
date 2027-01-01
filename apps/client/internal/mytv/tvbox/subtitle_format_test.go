package tvbox

import (
	"strings"
	"testing"
	"time"
)

func TestSubtitleFormatRoundTrip(t *testing.T) {
	rows := ParseSubtitle([]byte("[Events]\nDialogue: 0,1:02:03.45,1:02:05.01,Default,,0,0,0,,{\\i1}你好\\N&lt;b&gt; &amp;"), "file.ass")
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	rows = append([]SubtitleCue{{Text: "invalid"}}, rows...)
	for format, start := range map[string]string{"vtt": "WEBVTT\n\n01:02:03.450", "srt": "1\n01:02:03,450"} {
		text := FormatSubtitle(rows, format)
		got := ParseSubtitle([]byte(text), "out."+format)
		if !strings.HasPrefix(text, start) || len(got) != 1 || got[0] != rows[1] {
			t.Fatal(text, got)
		}
	}
	if got := FormatSubtitle(rows, "txt"); got != "你好\n<b> &\n" {
		t.Fatal(got)
	}
	if FormatSubtitle(rows, "ass") != "" || FormatSubtitle(rows[:1], "vtt") != "" {
		t.Fatal("invalid export")
	}
}

func TestSubtitleFormatNoInjectedBlock(t *testing.T) {
	text := FormatSubtitle([]SubtitleCue{{Start: time.Second, End: 2 * time.Second, Text: "hello\r\n\r\n00:10 --> 00:20\nworld"}}, "vtt")
	if strings.Contains(text, "00:10 -->") || strings.Contains(text, "hello\n\n") {
		t.Fatal(text)
	}
}

func TestOnlineSubtitleDoubleQuotedRows(t *testing.T) {
	got := parseSubf2mList(`<li class="item"><a href="/subtitles/test/english/123"></a></li>`, "english", "en", "英文", OnlineSubQuery{})
	if len(got) != 1 || !strings.HasSuffix(got[0].URL, "/123/download") {
		t.Fatal(got)
	}
}
