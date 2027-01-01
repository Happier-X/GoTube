package main

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
)

func (c *dpClient) comments(ctx context.Context, id string) (commentBatch, error) {
	var src struct {
		Status, ManifestURL string
		Manifest            string `json:"manifest_url"`
	}
	if err := c.call(ctx, "danmuku/episodes/"+url.PathEscape(id)+"/source", nil, &src); err != nil {
		return commentBatch{}, err
	}
	raw := firstNonempty(src.Manifest, src.ManifestURL)
	root, err := url.Parse(raw)
	if err != nil || src.Status != "ready" || !cmsMediaURL(raw) {
		return commentBatch{}, errDPResponse
	}
	var batch commentBatch
	type part struct {
		raw string
		ms  bool
	}
	queue := []part{{raw, false}}
	remaining := int64(24 << 20)
	for i := 0; i < len(queue) && i < 65 && remaining > 0 && len(batch.items) < 100000; i++ {
		p := queue[i]
		data, err := c.read(ctx, p.raw, nil, !strings.HasPrefix(p.raw, dpOrigin+"/v1/"), min(remaining, 6<<20))
		if ctx.Err() != nil {
			return commentBatch{}, ctx.Err()
		}
		if err != nil {
			if i == 0 {
				return commentBatch{}, err
			}
			continue
		}
		remaining -= int64(len(data))
		var doc map[string]json.RawMessage
		if json.Unmarshal(data, &doc) != nil {
			doc = map[string]json.RawMessage{"items": data}
		}
		ms := p.ms || doc["from_ms"] != nil || strings.HasPrefix(string(doc["schema_version"]), `"danmu`)
		switch string(doc["timebase"]) {
		case `"ms"`, `"milliseconds"`:
			ms = true
		case `"s"`, `"sec"`, `"seconds"`:
			ms = false
		}
		add := func(raw json.RawMessage) {
			var rows []json.RawMessage
			if json.Unmarshal(raw, &rows) != nil {
				return
			}
			for _, r := range rows {
				if len(batch.items) >= 100000 {
					return
				}
				if item, ok := dpComment(r, ms); ok {
					batch.items = append(batch.items, item)
				}
			}
		}
		for _, key := range []string{"items", "danmaku", "danmuku", "comments", "data"} {
			add(doc[key])
		}
		if i != 0 || len(batch.items) > 0 {
			continue
		}
		for _, key := range []string{"windows", "segments", "chunks"} {
			var windows []struct {
				URL   string
				Items json.RawMessage
			}
			if json.Unmarshal(doc[key], &windows) != nil {
				continue
			}
			for _, w := range windows {
				if len(w.Items) > 2 {
					add(w.Items)
					continue
				}
				if u, e := root.Parse(w.URL); w.URL != "" && e == nil && cmsMediaURL(u.String()) && len(queue) < 65 {
					queue = append(queue, part{u.String(), ms})
				}
			}
		}
	}
	if len(batch.items) == 0 {
		return batch, errDPResponse
	}
	return batch, nil
}
func dpComment(raw json.RawMessage, ms bool) (timedComment, bool) {
	var text, stamp string
	if len(raw) > 0 && raw[0] == '[' {
		var a []cmsValue
		if json.Unmarshal(raw, &a) != nil || len(a) < 5 {
			return timedComment{}, false
		}
		stamp, text = string(a[0]), string(a[4])
		ms = ms || len(a) > 5 && strings.HasPrefix(string(a[5]), "dmc_")
	} else {
		var r struct {
			Content, Text, M, P string
			Time, TimeMs        cmsValue
			Millis              cmsValue `json:"time_ms"`
		}
		if json.Unmarshal(raw, &r) != nil {
			return timedComment{}, false
		}
		text = firstNonempty(r.Content, r.Text, r.M)
		stamp = firstNonempty(string(r.TimeMs), string(r.Millis))
		if stamp != "" {
			ms = true
		} else {
			stamp = firstNonempty(strings.SplitN(r.P, ",", 2)[0], string(r.Time))
		}
	}
	n, err := strconv.ParseFloat(strings.TrimSpace(stamp), 64)
	if ms {
		n /= 1000
	}
	text = truncateRunes(strings.Join(strings.Fields(text), " "), 60)
	if err != nil || !(n >= 0 && n < 86400) || text == "" {
		return timedComment{}, false
	}
	return timedComment{Second: int(n), Text: text}, true
}
