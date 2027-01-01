package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestBoxLiveRates(t *testing.T) {
	var m liveRateMeter
	for n := 0; n <= 20; n++ {
		frames, drops := n*24, n
		m.add(liveStreamSample{AtMs: int64(n+1) * 1000, Bytes: int64(n/4) * 4096, BufferMs: int64(n) * 500, Playing: true, Rendered: &frames, Dropped: &drops})
		if n == 0 && m.info.download != -1 {
			t.Fatal("first sample has rate")
		}
	}
	if len(m.samples) != 13 || m.info.download != 1024 || m.info.measuredBits != 5461 || m.info.measuredFPS != 25 {
		t.Fatalf("%+v", m.info)
	}
	s := m.info.liveStreamSample
	s.AtMs += 1000
	s.Playing = false
	m.add(s)
	if m.info.measuredBits != 0 || m.info.measuredFPS != 0 {
		t.Fatal("pause contaminated estimates")
	}
	s.AtMs += 1000
	frames := 1
	s.Rendered = &frames
	m.add(s)
	if m.info.download != -1 || len(m.samples) != 1 {
		t.Fatal("decoder reset")
	}
	s.Bytes = 0
	s.AtMs += 1000
	m.add(s)
	if len(m.samples) != 1 {
		t.Fatal("byte reset")
	}
	s.AtMs += 90000
	m.add(s)
	if m.info.download != -1 || len(m.samples) != 1 {
		t.Fatal("background time contaminated download rate")
	}
}

func TestBoxLiveInfoPrivacy(t *testing.T) {
	var s liveStreamSample
	if err := json.Unmarshal([]byte(`{"atMs":1000,"bytes":1048576,"audio":"audio/mp4a-latm","channels":2,"sampleHz":48000,"audioBits":128000,"delayMs":0,"url":"https://secret","headers":"secret"}`), &s); err != nil {
		t.Fatal(err)
	}
	var m liveRateMeter
	m.add(s)
	got := m.info.text()
	for _, want := range []string{"1.0 MiB", "AAC", "48000 Hz", "2 声道", "128 kb/s", "直播延迟  0.0 秒"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
	if strings.Contains(got, "视频") || strings.Contains(got, "secret") {
		t.Fatal(got)
	}
	s.Video = "https://secret"
	s.Decoder = "Cookie: secret"
	m.add(s)
	if strings.Contains(m.info.text(), "secret") {
		t.Fatal(m.info.text())
	}
}

func TestBoxLiveVideo(t *testing.T) {
	var sample liveStreamSample
	if err := json.Unmarshal([]byte(`{"atMs":1500,"video":"video/avc","width":1920,"height":1080,"fps":29.97,"decoder":"c2.android.avc.decoder","rendered":30,"dropped":0,"videoBits":3000000,"bufferMs":2500}`), &sample); err != nil {
		t.Fatal(err)
	}
	var meter liveRateMeter
	meter.add(sample)
	got := meter.info.text()
	for _, want := range []string{"H.264", "1920 × 1080", "29.97 fps", "c2.android.avc.decoder", "丢帧 0", "3000 kb/s", "2.5 秒"} {
		if !strings.Contains(got, want) {
			t.Fatal(got)
		}
	}
}

func TestBoxLiveDialog(t *testing.T) {
	for _, size := range [][2]float32{{320, 640}, {640, 320}, {1024, 768}} {
		open := ui.NewSignal(true)
		calls := 0
		tt := newTestUI(t, func() {
			liveStreamDialog(open, func() liveStreamInfo {
				calls++
				return liveStreamInfo{liveStreamSample: liveStreamSample{AtMs: 1000, Video: "video/avc", Width: 1920, Height: 1080, Decoder: "c2.android.avc.decoder"}}
			})
		}, size[0], size[1])
		before := calls
		tt.Advance(time.Second)
		if calls <= before {
			t.Fatal("no refresh")
		}
		r, ok := tt.Find("关闭")
		if !ok || r.X < 0 || r.Y < 0 || r.X+r.W > size[0] || r.Y+r.H > size[1] {
			t.Fatalf("%v: %+v", size, r)
		}
		if err := tt.Click("关闭"); err != nil || open.Peek() {
			t.Fatal("close", err)
		}
		tt.Advance(time.Second)
		before = calls
		tt.Advance(2 * time.Second)
		if calls != before {
			t.Fatal("refresh after close")
		}
		tt.Close()
	}
}
