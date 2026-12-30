package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestPhoneSharedSettings(t *testing.T) {
	p := settings{Username: "private-account", LastQuery: "private-search", DisableAutoSource: true, PhoneNotifications: true, HomeModules: normalizeHomeModules(nil)}
	n := readPhoneSettings(&p, map[string]string{"saveLivePlayRecords": "true", "liveAutoSpeedTest": "true", "nextEpisodePreCache": "true", "disableAutoLoadDanmaku": "false", "disableEpisodeTitleFetch": "true", "disableDuanjuVertical": "true", "tmdb_backdrop_disabled": "true", "quickForwardSeconds": "31.5", "seekStepSeconds": "17", "danmakuMaxCount": "0"})
	if n != 10 || !p.SaveLive || !p.LiveSpeed || !p.NoVertical || !p.DisableBackdrop || !p.NextEpisodePreCache || !p.DisableEpisodeTitles || p.quickSeconds() != 32 || p.seekSeconds() != 17 || p.commentLimit() != 0 || !p.autoComments(androidHomeConfig{}) {
		t.Fatal(n)
	}
	if readPhoneSettings(&p, map[string]string{"disableAutoLoadDanmaku": "0", "quickForwardSeconds": "NaN", "seekStepSeconds": "-1", "danmakuMaxCount": "-1"}) != 0 {
		t.Fatal("invalid cloud values")
	}
	c := newAPIClient("https://site.example", "")
	calls := 0
	c.http.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.Path != syncPath {
			t.Fatal(r.URL.Path)
		}
		if calls == 1 && r.Method == "GET" {
			return updateResponse(200, `{"payload":{"version":1,"data":{"bufferStrategy":"balanced","homeModules":"[{\"id\":\"extension\",\"enabled\":true}]"}}}`), nil
		}
		if r.Method != "PUT" {
			t.Fatal(r.Method)
		}
		raw, _ := io.ReadAll(r.Body)
		var result cloudSettings
		if json.Unmarshal(raw, &result) != nil || result.Payload == nil || strings.Contains(string(raw), "private-") || strings.Contains(string(raw), "phoneNotifications") {
			t.Fatal("unsafe backup")
		}
		d := result.Payload.Data
		if d["bufferStrategy"] != "balanced" || d["saveLivePlayRecords"] != "true" || d["seekStepSeconds"] != "17" || !strings.Contains(d["homeModules"], "extension") {
			t.Fatal("lost settings")
		}
		return updateResponse(200, `{"ok":true}`), nil
	})
	if err := c.savePhoneCloud(t.Context(), p); err != nil || calls != 2 {
		t.Fatal(err, calls)
	}
	var stamp int64
	if _, err := mergePhoneSettings(cloudSettings{UpdatedAt: &stamp}, p); err == nil {
		t.Fatal("overwrote broken copy")
	}
}
func TestPhoneVariantAttributes(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/index.m3u8")
	for _, track := range []string{"AUDIO", "VIDEO", "SUBTITLES"} {
		text := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=4000000, " + track + " = \"main, stereo\"\npaired.m3u8"
		if variants, first := phoneVariants(base, text); len(variants) != 0 || first != "https://cdn.example/path/paired.m3u8" {
			t.Errorf("%s variant offered without its tracks: %v", track, variants)
		}
	}
	for name, attrs := range map[string]string{
		"spaces":    " BANDWIDTH = 2000000 , RESOLUTION = 1280x720",
		"quoted":    `NAME="HD,AUDIO=stereo,BANDWIDTH=1",CODECS="avc1.4d,mp4a.40",RESOLUTION=1280x720,BANDWIDTH=2000000`,
		"unrelated": `X-AUDIO="stereo",AVERAGE-BANDWIDTH=1000000,RESOLUTION=1280x720,BANDWIDTH=2000000`,
	} {
		text := "#EXTM3U\n#EXT-X-STREAM-INF:" + attrs + "\n# comment\n\nquality?id=2&sig=a%2Bb"
		variants, first := phoneVariants(base, text)
		if len(variants) != 1 || variants[0].Name != "720p 2000 kbps" || variants[0].URL != first || first != "https://cdn.example/path/quality?id=2&sig=a%2Bb" {
			t.Errorf("%s: wrong independent variant %v", name, variants)
		}
	}
}

func TestPhonePlaylistBOM(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/index.m3u8")
	master := "\ufeff#EXTM3U\r\n#EXT-X-STREAM-INF:BANDWIDTH=2000000\r\nmedia.m3u8"
	if variants, _ := phoneVariants(base, master); len(variants) != 1 {
		t.Error("BOM hid quality options")
	}
	requests := 0
	speed := liveSpeed(t.Context(), func(ctx context.Context, raw string) (*http.Response, error) {
		requests++
		switch raw {
		case base.String():
			return updateResponse(200, master), nil
		case "https://cdn.example/path/media.m3u8":
			return updateResponse(200, "\ufeff#EXTM3U\nclip.ts"), nil
		case "https://cdn.example/path/clip.ts":
			return updateResponse(206, strings.Repeat("a", 2048)), nil
		}
		t.Fatal("unexpected URL", raw)
		return nil, nil
	}, base.String())
	if !strings.Contains(speed, "KB/s") || requests != 3 {
		t.Fatal("BOM prevented segment speed test", speed, requests)
	}
}

func TestPhoneVariantEmbeddedAudio(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/master.m3u8")
	const stream = "#EXT-X-STREAM-INF:BANDWIDTH=2000000, AUDIO = \"main, stereo\"\nmedia.m3u8\n"
	const embedded = "#EXT-X-MEDIA:GROUP-ID = \"main, stereo\", TYPE = AUDIO, NAME=\"Original\"\n"
	const external = "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"main, stereo\",NAME=\"Dub\",URI=\"dub.m3u8\"\n"
	for _, tc := range []struct {
		body string
		ok   bool
	}{
		{embedded + stream, true},
		{stream + embedded, true},
		{embedded + stream + external, false},
		{external + embedded + stream, false},
		{strings.Replace(embedded, "main, stereo", "other", 1) + stream, false},
	} {
		master := "#EXTM3U\n" + tc.body
		items, _ := phoneVariants(base, master)
		got, err := parseMoviePlaylist(base, strings.NewReader(master))
		if (len(items) == 1) != tc.ok || (err == nil) != tc.ok || tc.ok && got.variant != items[0].URL {
			t.Errorf("standalone=%v, items=%v download=%q err=%v\n%s", tc.ok, items, got.variant, err, master)
		}
	}
}

func TestPhoneVariantPaddedTags(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/master.m3u8")
	const embedded = "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"g:1\",NAME=\"Original\"\n"
	const external = "#EXT-X-MEDIA \t: TYPE=AUDIO,GROUP-ID=\"g:1\",URI=\"dub.m3u8\"\n"
	const stream = "#EXT-X-STREAM-INF:BANDWIDTH=3000000,AUDIO=\"g:1\"\nvideo.m3u8\n"
	const fallback = "#EXT-X-STREAM-INF\t: BANDWIDTH=1000000\nlow.m3u8?sig=x:y\n"
	for _, body := range []string{fallback, embedded + stream + external + fallback, external + embedded + stream + fallback} {
		master := "#EXTM3U\n" + body
		items, _ := phoneVariants(base, master)
		got, err := parseMoviePlaylist(base, strings.NewReader(master))
		if err != nil || len(items) != 1 || items[0].URL != "https://cdn.example/path/low.m3u8?sig=x:y" || got.variant != items[0].URL {
			t.Errorf("items=%v download=%q err=%v\n%s", items, got.variant, err, master)
		}
	}
}

func TestPhoneVariantInvalidDeclarations(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/master.m3u8")
	for _, raw := range []string{
		"#EXTM3U-invalid\n#EXT-X-STREAM-INF:BANDWIDTH=2000000",
		"#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2000000,NAME=\"unclosed,AUDIO = main",
		"#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2000000,AUDIO=\"\"",
		"#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=2000000,BANDWIDTH=1000",
	} {
		text := raw + "\nstream.m3u8"
		if items, _ := phoneVariants(base, text); len(items) != 0 {
			t.Errorf("unsafe manual variant %v from %s", items, raw)
		}
		if _, err := parseMoviePlaylist(base, strings.NewReader(text)); err == nil {
			t.Errorf("invalid download accepted: %s", raw)
		}
	}
}

func TestPhoneStreamingChoices(t *testing.T) {
	base, _ := url.Parse("https://cdn.example/path/index.m3u8")
	text := "#EXTM3U\n#EXT-X-STREAM-INF:BANDWIDTH=4000000,RESOLUTION=1920x1080\nhigh.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=10000,AUDIO=\"external\"\nlo.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=90000,SUBTITLES=\"captions\"\nsub.m3u8\n#EXT-X-STREAM-INF:BANDWIDTH=10000\nhttp://example.com/a"
	variants, first := phoneVariants(base, text)
	if len(variants) != 1 || variants[0].URL != "https://cdn.example/path/high.m3u8" || variants[0].Name != "1080p 4000 kbps" || first != variants[0].URL {
		t.Fatal(variants)
	}
	requests := 0
	speed := liveSpeed(t.Context(), func(ctx context.Context, raw string) (*http.Response, error) {
		requests++
		switch raw {
		case base.String():
			return updateResponse(200, text), nil
		case first:
			return updateResponse(200, "#EXTM3U\npart.ts"), nil
		case "https://cdn.example/path/part.ts":
			return updateResponse(206, strings.Repeat("a", 2048)), nil
		}
		t.Fatal("unexpected stream")
		return nil, nil
	}, base.String())
	if !strings.Contains(speed, "KB/s") || requests != 3 {
		t.Fatal(speed, requests)
	}
	source, id, r := liveRecord(liveItem{Key: "a", Name: "频道源"}, liveItem{ID: "a-1", Name: "频道"})
	b, _ := json.Marshal(r)
	var item libraryEntry
	if json.Unmarshal(b, &item) != nil || !validChannelKey(source, id) || item.Origin != "live" || item.Index != 1 || item.TotalEpisodes != 1 {
		t.Fatal(string(b))
	}
	if len(limitComments(make([]timedComment, 20), 5)) != 5 {
		t.Fatal("comment cap")
	}
}

func TestPhoneBackupPreservesMetadata(t *testing.T) {
	var c cloudSettings
	if json.Unmarshal([]byte("{}"), &c) == nil || json.Unmarshal([]byte("null"), &c) == nil {
		t.Fatal("missing payload")
	}
	if err := json.Unmarshal([]byte("{\"payload\":null,\"updatedAt\":null}"), &c); err != nil {
		t.Fatal(err)
	}
	x := []homeModule{{ID: "a", Enabled: true}, {ID: "b"}}
	raw, err := mergeHomeModules(`[{"id":"b","label":"keep"},{"id":"extra","custom":123},{"id":"a","name":"original","nested":{"active":true}}]`, x)
	var rows []map[string]any
	if err != nil || json.Unmarshal([]byte(raw), &rows) != nil || len(rows) != 3 || rows[1]["custom"] != float64(123) || rows[2]["label"] != "keep" || rows[2]["order"] != float64(2) || rows[0]["enabled"] != true || rows[0]["name"] != "original" || rows[0]["nested"] == nil {
		t.Fatal(raw, err)
	}
	for _, bad := range []string{"null", "[{}]", `[{"id":"a"},{"id":"a"}]`} {
		if _, err := mergeHomeModules(bad, x); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestPhoneStreamSniff(t *testing.T) {
	responses := map[string]string{"https://example.com/channel": "#EXTM3U\nvariant", "https://example.com/variant": "#EXTM3U\nsegment", "https://example.com/segment": strings.Repeat("x", 4096)}
	fetch := func(ctx context.Context, raw string) (*http.Response, error) {
		return updateResponse(200, responses[raw]), nil
	}
	if !strings.Contains(liveSpeed(t.Context(), fetch, "https://example.com/channel"), "KB/s") {
		t.Fatal("extensionless playlist")
	}
	for _, body := range []string{"<html>expired</html>", "#EXTM3U\nchannel", ""} {
		responses["https://example.com/segment"] = body
		if liveSpeed(t.Context(), fetch, "https://example.com/channel") != "不可用" {
			t.Fatal(body)
		}
	}
}
