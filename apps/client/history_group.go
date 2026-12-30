package main

import "strings"

// Only display rows carry alternates. Keep source-specific records intact for
// episode lookup and fallback, and keep libraryEntry comparable for UI signals.
type historySources struct{ older []libraryEntry }

func (e libraryEntry) olderSources() []libraryEntry {
	if e.group == nil {
		return nil
	}
	return e.group.older
}

func (e libraryEntry) removalKeys() []string {
	keys := []string{e.Source + "+" + e.ID}
	for _, v := range e.olderSources() {
		keys = append(keys, v.Source+"+"+v.ID)
	}
	return keys
}

func (e libraryEntry) matchesLibraryQuery(q string) bool {
	if strings.Contains(strings.ToLower(e.Title+" "+e.SourceName), q) {
		return true
	}
	for _, v := range e.olderSources() {
		if strings.Contains(strings.ToLower(v.Title+" "+v.SourceName), q) {
			return true
		}
	}
	return false
}

// readScopedLibrary returns newest first. Never choose the highest episode or
// longest progress: the user may be rewatching. Episode totals vary by provider.
func groupedHistory(rows []libraryEntry) []libraryEntry {
	type identity struct{ title, year, cover string }
	type artwork struct{ title, cover string }
	years := map[artwork]string{}
	for _, e := range rows {
		if !e.seriesHistory() || !knownYear(e.Year) || e.Cover == "" {
			continue
		}
		k := artwork{watchTitleKey(e.Title), e.Cover}
		year := strings.TrimSpace(e.Year)
		if previous, ok := years[k]; ok && previous != year {
			year = "ambiguous"
		}
		years[k] = year
	}
	out := make([]libraryEntry, 0, len(rows))
	groups := map[identity]int{}
	for _, e := range rows {
		if !e.seriesHistory() {
			out = append(out, e)
			continue
		}
		k := identity{title: watchTitleKey(e.Title), year: strings.TrimSpace(e.Year)}
		if !knownYear(k.year) {
			y := years[artwork{k.title, e.Cover}]
			if e.Cover == "" || y == "ambiguous" {
				out = append(out, e)
				continue
			}
			k.year = y
			if y == "" {
				k.cover = e.Cover
			}
		}
		if i, ok := groups[k]; ok {
			if out[i].group == nil {
				out[i].group = &historySources{}
			}
			out[i].group.older = append(out[i].group.older, e)
			continue
		}
		groups[k] = len(out)
		out = append(out, e)
	}
	return out
}

func (e libraryEntry) seriesHistory() bool {
	return e.Origin != "live" && !e.IsShort && e.Source != "directplay" && e.Source != "" && e.ID != "" && watchTitleKey(e.Title) != ""
}
