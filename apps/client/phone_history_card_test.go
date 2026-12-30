package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func TestPendingCardAfterRestart(t *testing.T) {
	store := &deviceStore{dir: t.TempDir(), historyCards: historyCipher(bytes.Repeat([]byte{7}, 32))}
	c := newAPIClient("https://site.example", "token")
	c.scope = &sourceScope{}
	keys := []string{}
	c.scope.keys.Store(&keys)
	h := newEpisodeHistory(store, c.base, "viewer")
	d := searchResult{Source: "firstSource", ID: "first-id-123", Title: "心诉", Year: "2026", Episodes: []string{"one", "two"}, EpisodeTitles: []string{"EP01", "EP02"}}
	record := playRecord{Title: d.Title, Year: d.Year, SourceName: "如意资源", Index: 2, PlayTime: 370, TotalTime: 2400, TotalEpisodes: 2, SaveTime: time.Now().UnixMilli(), Cover: "https://example.org/private.jpg"}
	if err := h.record(&d, record, true)(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(h.file)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{d.Title, d.Source, d.ID, record.SourceName, record.Cover} {
		if bytes.Contains(data, []byte(v)) {
			t.Fatal("plaintext card data")
		}
	}
	restored := newEpisodeHistory(store, c.base, "viewer")
	overlay := restored.historyOverlay()
	rows, err := overlay.display(c, nil, context.DeadlineExceeded)
	if err != nil || len(rows) != 1 || !rows[0].localOnly || rows[0].Title != d.Title || rows[0].ID != d.ID || rows[0].EpisodeLabel != "EP02" || rows[0].restartOrResume() != 370 || rows[0].Cover != "" {
		t.Fatal(rows, err)
	}
	if rows, err := overlay.display(c, nil, nil); err != nil || len(rows) != 1 || rows[0].localOnly {
		t.Fatal("online fallback", err)
	}
	for _, problem := range []error{errSessionExpired, &apiError{Status: 403}, errors.New("invalid response")} {
		if rows, err := overlay.display(c, nil, problem); err == nil || len(rows) != 0 {
			t.Fatal("unexpected fallback")
		}
	}
	c.scope.keys.Store(nil)
	if _, err := overlay.display(c, nil, context.DeadlineExceeded); err == nil {
		t.Fatal("unknown scope")
	}
	special := []string{d.Source}
	c.scope.keys.Store(&special)
	if _, err := overlay.display(c, nil, context.DeadlineExceeded); err == nil {
		t.Fatal("wrong scope")
	}
	c.scope.keys.Store(&keys)
	other := newEpisodeHistory(store, c.base, "other")
	if err := os.WriteFile(other.file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if got := newEpisodeHistory(store, c.base, "other").historyOverlay().merge(c, nil); len(got) != 0 {
		t.Fatal("cross-account card")
	}
	restored.confirm(progressIdentity(&d), 1, restored.revision)
	<-restored.diskTail
	if got := newEpisodeHistory(store, c.base, "viewer").historyOverlay().merge(c, nil); len(got) != 0 {
		t.Fatal("confirmed card came back")
	}
	if err := h.prepareRemoval([]string{d.Source + "+" + d.ID}).commit()(); err != nil {
		t.Fatal(err)
	}
	if len(newEpisodeHistory(store, c.base, "viewer").historyOverlay()) != 0 {
		t.Fatal("deleted progress came back")
	}
}
