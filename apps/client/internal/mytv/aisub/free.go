// Adapted from MyDouyin ce63a428cf4f internal/yt and internal/tiktok translation (Apache-2.0). See ../NOTICE.
package aisub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type freeClient struct {
	mu            sync.RWMutex
	http          *http.Client
	transCache    map[string]string
	transCooldown [3]time.Time
}
type SubtitleCue struct{ Text, Translated string }

var onlineTranslator = &freeClient{http: &http.Client{Timeout: 20 * time.Second, Transport: systemClient.Transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}, transCache: map[string]string{}}

func (c *freeClient) lines(ctx context.Context, text []string, source, target string) ([]string, error) {
	in := make([]SubtitleCue, len(text))
	for i, line := range text {
		in[i].Text = line
	}
	result, err := c.TranslateSubtitlesFrom(ctx, in, source, target)
	out := make([]string, len(text))
	for i, line := range result {
		if line.Translated != line.Text {
			out[i] = line.Translated
		}
	}
	if err != nil {
		return out, errors.New("在线翻译服务暂时不可用")
	}
	return out, nil
}

const (
	clients5Provider = iota
	googleProvider
	myMemoryProvider
)

var errTranslationCooling = errors.New("yt: translation provider in cooldown")

// IsChinese is whether s is Chinese already, so that translating it into
// Chinese leaves it as it is: mostly Han, with no kana or hangul, which make
// a line of kanji Japanese or Korean (#1125).
func IsChinese(s string) bool {
	for _, r := range s {
		if unicode.In(r, unicode.Hiragana, unicode.Katakana, unicode.Hangul) {
			return false
		}
	}
	return IsMostlyChinese(s)
}

// TranslateSubtitles translates unique cues in bounded batches and restores them to cue order.
func (c *freeClient) TranslateSubtitles(ctx context.Context, cues []SubtitleCue, targetLang string) ([]SubtitleCue, error) {
	return c.TranslateSubtitlesFrom(ctx, cues, "en", targetLang)
}

// TranslateSubtitlesFrom supplies the source language for providers that require it.
func (c *freeClient) TranslateSubtitlesFrom(ctx context.Context, cues []SubtitleCue, sourceLang, targetLang string) ([]SubtitleCue, error) {
	if len(cues) == 0 {
		return cues, nil
	}
	if targetLang == "" {
		targetLang = "zh-CN"
	}
	out := append([]SubtitleCue(nil), cues...)
	if sourceLang == "" {
		sourceLang = "en"
	}
	cachePrefix := sourceLang + "\x00" + targetLang + "\x00"
	var texts []string
	index := make(map[string]int)
	cueIndex := make([]int, len(out))
	c.mu.RLock()
	for i := range out {
		text := strings.TrimSpace(out[i].Text)
		cueIndex[i] = -1
		if text == "" || ((targetLang == "zh" || strings.HasPrefix(strings.ToLower(targetLang), "zh-")) && IsChinese(text)) {
			out[i].Translated = text
			continue
		}
		if cached, ok := c.transCache[cachePrefix+text]; ok {
			out[i].Translated = cached
			continue
		}
		idx, ok := index[text]
		if !ok {
			idx = len(texts)
			index[text] = idx
			texts = append(texts, text)
		}
		cueIndex[i] = idx
	}
	c.mu.RUnlock()
	if len(texts) == 0 {
		return out, nil
	}

	const batchSize, maxWorkers = 24, 6
	batches := (len(texts) + batchSize - 1) / batchSize
	translated := make([]string, len(texts))
	errs := make([]error, batches)
	workers := min(batches, maxWorkers)
	var group sync.WaitGroup
	for worker := range workers {
		group.Go(func() {
			for batch := worker; batch < batches && ctx.Err() == nil; batch += workers {
				start, end := batch*batchSize, min((batch+1)*batchSize, len(texts))
				result, err := c.translateBatch(ctx, texts[start:end], sourceLang, targetLang)
				copy(translated[start:end], result)
				errs[batch] = err
			}
		})
	}
	group.Wait()

	var anyTranslated bool
	c.mu.Lock()
	for i, text := range translated {
		if text != "" {
			anyTranslated = true
			if len(c.transCache) >= 4000 {
				clear(c.transCache)
			}
			c.transCache[cachePrefix+texts[i]] = text
		}
	}
	c.mu.Unlock()
	for i, idx := range cueIndex {
		if idx >= 0 && translated[idx] != "" {
			out[i].Translated = translated[idx]
		}
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if !anyTranslated {
		for _, err := range errs {
			if err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

func (c *freeClient) translateRequest(ctx context.Context, provider int, method, endpoint string, form url.Values) ([]byte, error) {
	c.mu.RLock()
	until := c.transCooldown[provider]
	c.mu.RUnlock()
	if time.Now().Before(until) {
		return nil, errTranslationCooling
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	}
	req.Header.Set("User-Agent", "GoTube")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		now := time.Now()
		until := now.Add(time.Minute)
		if value := resp.Header.Get("Retry-After"); value != "" {
			if seconds, err := strconv.Atoi(value); err == nil && seconds > 0 {
				until = now.Add(time.Duration(min(seconds, 3600)) * time.Second)
			} else if date, err := http.ParseTime(value); err == nil && date.After(now) {
				until = date
			}
		}
		c.mu.Lock()
		if until.After(c.transCooldown[provider]) {
			c.transCooldown[provider] = until
		}
		c.mu.Unlock()
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("yt: translate HTTP %d", resp.StatusCode)
	}
	return body, err
}

func (c *freeClient) translateBatch(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	lang := url.QueryEscape(targetLang)
	endpoint := "https://clients5.google.com/translate_a/t?client=dict-chrome-ex&sl=auto&tl=" + lang
	body, err := c.translateRequest(ctx, clients5Provider, http.MethodPost, endpoint, url.Values{"q": texts})
	if err == nil {
		if out, err := ParseClients5TranslateReply(body, len(texts)); err == nil && len(out) == len(texts) {
			return out, nil
		}
	}

	// A joined reply is usable only if its line boundaries match the cues.
	joined := strings.Join(texts, "\n")
	if len(texts) == 1 || strings.Count(joined, "\n") == len(texts)-1 {
		endpoint = "https://translate.googleapis.com/translate_a/single?client=gtx&sl=auto&tl=" + lang + "&dt=t"
		body, err = c.translateRequest(ctx, googleProvider, http.MethodPost, endpoint, url.Values{"q": {joined}})
		if err == nil {
			if reply, err := ParseGoogleTranslateReply(body); err == nil && reply != "" {
				if lines := translatedLines(reply, len(texts)); lines != nil {
					return lines, nil
				}
			}
		}
	}
	return c.translateMyMemory(ctx, texts, sourceLang, targetLang)
}

func translatedLines(reply string, count int) []string {
	if count == 1 {
		return []string{strings.TrimSpace(reply)}
	}
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	if len(lines) != count {
		return nil
	}
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	return lines
}

func (c *freeClient) translateMyMemory(ctx context.Context, texts []string, sourceLang, targetLang string) ([]string, error) {
	const maxChunk = 380
	out := make([]string, len(texts))
	var firstErr error
	for start := 0; start < len(texts); {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		end, size := start+1, len(texts[start])
		if !strings.ContainsAny(texts[start], "\r\n") {
			for end < len(texts) && size+1+len(texts[end]) <= maxChunk && !strings.ContainsAny(texts[end], "\r\n") {
				size += 1 + len(texts[end])
				end++
			}
		}
		text := strings.Join(texts[start:end], "\n")
		if len(text) > 500 {
			if firstErr == nil {
				firstErr = errors.New("yt: subtitle exceeds the MyMemory query limit")
			}
			start = end
			continue
		}
		query := url.Values{"q": {text}, "langpair": {sourceLang + "|" + targetLang}}
		body, err := c.translateRequest(ctx, myMemoryProvider, http.MethodGet, "https://api.mymemory.translated.net/get?"+query.Encode(), nil)
		if err == nil {
			var reply string
			reply, err = ParseMyMemoryTranslateReply(body)
			if err == nil {
				lines := translatedLines(reply, end-start)
				if lines == nil {
					err = errors.New("yt: MyMemory changed subtitle line boundaries")
				} else {
					copy(out[start:end], lines)
				}
			}
		}
		if errors.Is(err, errTranslationCooling) {
			if firstErr != nil {
				return out, firstErr
			}
			return out, err
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
		start = end
	}
	return out, firstErr
}

type translateHTTPError struct {
	provider string
	status   int
	detail   string
}

func (e *translateHTTPError) Error() string {
	if e.detail != "" {
		return fmt.Sprintf("翻译服务返回 HTTP %d (%s)", e.status, e.detail)
	}
	return fmt.Sprintf("翻译服务返回 HTTP %d", e.status)
}

func (e *translateHTTPError) rateLimited() bool {
	return e.status == http.StatusTooManyRequests || e.status == http.StatusForbidden || e.status == http.StatusServiceUnavailable
}

// IsMostlyChinese reports whether s already contains predominantly Chinese characters.
func IsMostlyChinese(s string) bool {
	var han, letters int
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			han++
			letters++
		} else if unicode.IsLetter(r) {
			letters++
		}
	}
	if letters == 0 {
		return true
	}
	return han >= 2 && han*100 >= letters*35
}

// ParseGoogleTranslateReply decodes the nested JSON array returned by
// translate.googleapis.com/translate_a/single?client=gtx&dt=t.
func ParseGoogleTranslateReply(body []byte) (string, error) {
	var top []any
	if err := json.Unmarshal(body, &top); err != nil {
		return "", err
	}
	if len(top) == 0 {
		return "", fmt.Errorf("tiktok: empty translate response")
	}
	sentences, ok := top[0].([]any)
	if !ok {
		return "", fmt.Errorf("tiktok: unexpected translate payload")
	}
	var b strings.Builder
	for _, item := range sentences {
		seg, ok := item.([]any)
		if !ok || len(seg) == 0 {
			continue
		}
		if part, ok := seg[0].(string); ok {
			b.WriteString(part)
		}
	}
	return strings.TrimSpace(b.String()), nil
}

// ParseClients5TranslateReply decodes the JSON array returned by
// clients5.google.com/translate_a/t?client=dict-chrome-ex.
// It supports both `[["translated","srcLang"], ...]` and `["translated1", ...]`.
func ParseClients5TranslateReply(body []byte, expected int) ([]string, error) {
	var raw []any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("tiktok: empty clients5 translate response")
	}
	// Single-item flat shape: ["translated", "en"]
	if expected == 1 {
		if first, ok := raw[0].(string); ok {
			return []string{strings.TrimSpace(first)}, nil
		}
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		switch v := item.(type) {
		case []any:
			if len(v) > 0 {
				if s, ok := v[0].(string); ok {
					out = append(out, strings.TrimSpace(s))
				}
			}
		case string:
			out = append(out, strings.TrimSpace(v))
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("tiktok: unexpected clients5 translate payload")
	}
	return out, nil
}

// ParseMyMemoryTranslateReply decodes api.mymemory.translated.net/get JSON.
func ParseMyMemoryTranslateReply(body []byte) (string, error) {
	var payload struct {
		ResponseData struct {
			TranslatedText string `json:"translatedText"`
		} `json:"responseData"`
		QuotaFinished   bool   `json:"quotaFinished"`
		ResponseStatus  any    `json:"responseStatus"`
		ResponseDetails string `json:"responseDetails"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", err
	}
	if payload.QuotaFinished {
		return "", &translateHTTPError{provider: "mymemory", status: http.StatusTooManyRequests, detail: "quota"}
	}
	switch st := payload.ResponseStatus.(type) {
	case float64:
		if int(st) != http.StatusOK && int(st) != 0 {
			return "", &translateHTTPError{provider: "mymemory", status: int(st), detail: payload.ResponseDetails}
		}
	case string:
		if st != "" && st != "200" {
			return "", &translateHTTPError{provider: "mymemory", status: http.StatusTooManyRequests, detail: payload.ResponseDetails}
		}
	}
	text := strings.TrimSpace(payload.ResponseData.TranslatedText)
	if strings.Contains(strings.ToUpper(text), "MYMEMORY WARNING") {
		return "", &translateHTTPError{provider: "mymemory", status: http.StatusTooManyRequests, detail: "quota"}
	}
	if text == "" {
		return "", fmt.Errorf("tiktok: empty mymemory translate response")
	}
	return text, nil
}
