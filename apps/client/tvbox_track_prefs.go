package main

import "strings"

// Track numbers are local to the file. Keep a digest of the label, never
// the raw label (which can contain a signed URL or a local filename).
func trackKey(label string) string {
	label = strings.Join(strings.Fields(strings.ToLower(label)), " ")
	if label == "" || label == "und" || label == "未知语言" {
		return ""
	}
	lang := ""
	for _, group := range [][]string{
		{"yue", "粤语", "粵語", "cantonese"},
		{"zh", "chi", "zho", "cmn", "中文", "国语", "普通话", "简中", "繁中", "简体", "繁体", "chinese", "mandarin"},
		{"en", "eng", "英语", "英文", "english"},
		{"ja", "jpn", "日语", "日文", "日本語", "japanese"},
		{"ko", "kor", "韩语", "韩文", "korean"},
		{"fr", "fra", "fre", "法语", "french"},
		{"es", "spa", "西班牙语", "spanish"},
		{"de", "deu", "ger", "德语", "german"},
	} {
		for _, alias := range group {
			if label == alias || strings.HasPrefix(label, alias+"-") || strings.HasPrefix(label, alias+" ") || (alias[0] >= 128 && strings.Contains(label, alias)) {
				lang = group[0]
				break
			}
		}
		if lang != "" {
			break
		}
	}
	return lang + "|" + phoneKey(label)
}

func preferredTrack[T any](key string, tracks []T, label func(T) string) int {
	if key == "" {
		return -1
	}
	lang, _, _ := strings.Cut(key, "|")
	best := -1
	for i, t := range tracks {
		k := trackKey(label(t))
		if k == key {
			return i
		}
		if best < 0 && lang != "" && strings.HasPrefix(k, lang+"|") {
			best = i
		}
	}
	return best
}

func (r *vodRecorder) audioChoice() string {
	if r == nil {
		return ""
	}
	return r.entry.AudioChoice
}
func (r *vodRecorder) subtitleChoice() string {
	if r == nil {
		return ""
	}
	return r.entry.SubtitleChoice
}
func (r *vodRecorder) rememberAudio(label string) {
	if r != nil {
		r.entry.AudioChoice = trackKey(label)
		r.saveChoices()
	}
}
func (r *vodRecorder) rememberSubtitle(key string) {
	if r != nil {
		r.entry.SubtitleChoice = key
		r.saveChoices()
	}
}
func (r *vodRecorder) saveChoices() {
	// Before the first checkpoint, record() will save these on first play.
	if r.store != nil && !r.entry.UpdatedAt.IsZero() {
		_ = r.store.SaveHistory(r.entry)
	}
}
