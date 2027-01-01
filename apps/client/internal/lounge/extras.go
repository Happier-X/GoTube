package lounge

import (
	"encoding/json"
	"net/url"
	"path"
	"strings"
)

type subtitle struct {
	URL    string `json:"url"`
	Name   string `json:"name"`
	Lang   string `json:"lang"`
	Format string `json:"format"`
}

func loginPrompt(s string) bool {
	s = strings.ToLower(s)
	for _, v := range []string{"扫码", "未登录", "请登录", "先登录", "需要登录", "重新登录", "登录失效", "登录过期", "login required", "not logged in"} {
		if strings.Contains(s, v) {
			return true
		}
	}
	return false
}

func playerExtras(b []byte) ([]subtitle, bool) {
	type payload struct {
		Subs         []json.RawMessage
		Msg, Message string
	}
	var doc struct {
		payload
		Data payload
	}
	_ = json.Unmarshal(b, &doc)
	var out []subtitle
	seen := map[string]bool{}
	login := false
	for _, p := range []payload{doc.payload, doc.Data} {
		login = login || loginPrompt(p.Msg) || loginPrompt(p.Message)
		for _, row := range p.Subs {
			var sub subtitle
			if json.Unmarshal(row, &sub) != nil || !PublicURL(sub.URL) || inlineHeader.MatchString(sub.URL) || seen[sub.URL] {
				continue
			}
			u, _ := url.Parse(sub.URL)
			if sub.Format == "" {
				sub.Format = path.Ext(u.Path)
			}
			sub.Format = strings.TrimPrefix(strings.ToLower(sub.Format), ".")
			switch sub.Format {
			case "srt", "ass", "ssa", "vtt", "webvtt":
			default:
				continue
			}
			sub.Name, sub.Lang = label(sub.Name), label(sub.Lang)
			seen[sub.URL] = true
			out = append(out, sub)
			if len(out) == 8 {
				return out, login
			}
		}
	}
	return out, login
}
