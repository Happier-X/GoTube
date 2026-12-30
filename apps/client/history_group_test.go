package main

import (
	"net/http"
	"slices"
	"testing"
)

func TestGroupedHistoryResumeAndRemoval(t *testing.T) {
	c := newAPIClient("https://site.example", "token")
	c.http = &http.Client{Transport: updateRoundTrip(func(req *http.Request) (*http.Response, error) {
		return updateResponse(200, `{
 "b+2":{"title":"心诉","year":"2026","source_name":"艾旦影视","index":2,"total_episodes":18,"play_time":370,"save_time":10},
 "a+1":{"title":"心诉","year":"2026","source_name":"如意资源","index":2,"total_episodes":24,"play_time":2696,"save_time":30},
 "c+3":{"title":"隐瞒之事","year":"2026","index":7,"save_time":20}
 }`), nil
	})}
	raw, err := readLibrary(t.Context(), c, playRecordsPath)
	if err != nil || len(raw) != 3 {
		t.Fatal(err, raw)
	}
	rows := groupedHistory(raw)
	if len(rows) != 2 || rows[0].Source != "a" || rows[0].Index != 2 || rows[0].TotalEpisodes != 24 || rows[0].restartOrResume() != 2696 || rows[1].Source != "c" {
		t.Fatal(rows)
	}
	if !rows[0].matchesLibraryQuery("艾旦") || !rows[0].matchesLibraryQuery("如意") {
		t.Fatal("source filtering")
	}
	c.rememberHistoryLine(rows[0], rows)
	if c.historyLine == nil || c.historyLine.previous.Source != "b" {
		t.Fatal("lost backup")
	}
	if keys := visibleSelection(rows, map[string]bool{"a+1": true}); !slices.Equal(keys, []string{"a+1", "b+2"}) {
		t.Fatal(keys)
	}
	if keys := visibleSelection(rows, nil); len(keys) != 3 {
		t.Fatal(keys)
	}
	if raw[0].group != nil {
		t.Fatal("mutated underlying records")
	}
	// A newer rewatch can have both a lower episode and a shorter seek.
	raw[2].Index, raw[2].SaveTime = 1, 40
	latest := groupedHistory([]libraryEntry{raw[2], raw[0]})[0]
	if latest.Source != "b" || latest.Index != 1 || latest.restartOrResume() != 370 {
		t.Fatal(latest)
	}
	c.rememberHistoryLine(latest, nil)
	if c.historyLine != nil {
		t.Fatal("wrong episode backup")
	}
}

func TestGroupedHistoryIdentity(t *testing.T) {
	row := func(source, title, year string) libraryEntry {
		return libraryEntry{Source: source, ID: "1", playRecord: playRecord{Title: title, Year: year, Cover: "same.jpg"}}
	}
	a := row("a", "剧 第一季", "2026")
	b := row("b", "剧第一季", "unknown")
	if got := groupedHistory([]libraryEntry{a, b}); len(got) != 1 {
		t.Fatal(got)
	}
	other := row("c", "剧第一季", "2025")
	season := row("d", "剧第二季", "2026")
	live, short, direct := a, a, a
	live.Origin = "live"
	short.IsShort = true
	direct.Source = "directplay"
	if got := groupedHistory([]libraryEntry{a, b, other, season, live, short, direct}); len(got) != 7 {
		t.Fatal(got)
	}
	b.Cover = ""
	if got := groupedHistory([]libraryEntry{a, b}); len(got) != 2 {
		t.Fatal(got)
	}
}
