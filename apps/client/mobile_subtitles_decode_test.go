package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"golang.org/x/text/encoding/unicode"
)

func TestSubtitlePickerAndRemote(t *testing.T) {
	const ass = "[Script Info]\r\n[Events]\r\nDialogue: 0,0:00:01.00,0:00:03.00,Default,,0,0,0,,你好 🌞\r\n"
	raw, err := unicode.UTF16(unicode.LittleEndian, unicode.UseBOM).NewEncoder().String(ass)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	file, err := z.Create("movie.ass")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.Write([]byte(raw)); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	// The Android picker returns JSON base64, the desktop picker raw bytes.
	for _, payload := range [][]byte{[]byte(raw), b.Bytes()} {
		wire, _ := json.Marshal(base64.StdEncoding.EncodeToString(payload))
		var data []byte
		if err := json.Unmarshal(wire, &data); err != nil || !bytes.Equal(data, payload) {
			t.Fatal(err)
		}
		cues, script := localSubtitle(data)
		if subtitleAt(cues, 1500) != "你好 🌞" || !strings.Contains(script, "Dialogue:") {
			t.Fatal(cues, script)
		}
		client := &http.Client{Transport: updateRoundTrip(func(*http.Request) (*http.Response, error) {
			return updateResponse(200, string(payload)), nil
		})}
		rows := readTVSubtitles(t.Context(), client, tvSubtitle{url: "https://cdn.example/cue"})
		if subtitleAt(rows, 1500) != "你好 🌞" {
			t.Fatal(rows)
		}
	}
	if cues, script := localSubtitle([]byte(ass + strings.Repeat(" ", tvbox.MaxSubtitleBytes))); len(cues) > 0 || script != "" {
		t.Fatal("oversized input accepted")
	}
}
