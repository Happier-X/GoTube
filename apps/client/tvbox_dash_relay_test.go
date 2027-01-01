package main

import (
	"encoding/xml"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestDASHRelay(t *testing.T) {
	const source = "https://media.example/start.MPD?token=42"
	const mpd = `<?xml version="1.0"?><MPD xmlns="urn:mpeg:dash:schema:mpd:2011" xmlns:cenc="urn:mpeg:cenc:2013"><Location>other.mpd</Location><BaseURL>streams/</BaseURL><Period><AdaptationSet><SegmentTemplate initialization="init-$RepresentationID$.mp4" media="v-$Time$-$Number%05d$.m4s?a=1&amp;b=2"/><Representation id="h1" cenc:default_KID="sample"><BaseURL>hd/</BaseURL></Representation></AdaptationSet></Period></MPD>`
	c := newCMSHTTP()
	c.Transport = updateRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Referer() != "https://app.example/" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
			t.Error("wrong media headers")
		}
		var res *http.Response
		switch r.URL.String() {
		case source:
			res = updateResponse(200, mpd)
			r = r.Clone(r.Context())
			r.URL, _ = r.URL.Parse("/final/path.mpd")
		case "https://media.example/final/streams/hd/init-h1.mp4":
			res = updateResponse(200, "init")
		case "https://media.example/final/streams/hd/v-87-00021.m4s?a=1&b=2":
			if r.Header.Get("Range") != "bytes=1-4" {
				t.Error("range lost")
			}
			res = updateResponse(206, "test")
			res.Header.Set("Content-Range", "bytes 1-4/10")
		default:
			t.Error("unexpected URL", r.URL)
			return nil, errCMS
		}
		res.Request = r
		return res, nil
	})
	root, err := openLiveRelay(t.Context(), c, source, map[string]string{"Referer": "https://app.example/", "Cookie": "bad", "Authorization": "bad"})
	if err != nil || !strings.HasSuffix(root, "/stream.mpd") {
		t.Fatal(root, err)
	}
	read := func(raw, span string, status int) string {
		req, err := http.NewRequestWithContext(t.Context(), "GET", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		if span != "" {
			req.Header.Set("Range", span)
		}
		req.Header.Set("Origin", "http://mygo.localhost")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatal(resp.Status, err, string(body))
		}
		return string(body)
	}
	for range 2 {
		body := read(root, "", 200)
		if strings.Contains(body, "other.mpd") || !strings.Contains(body, "cenc:default_KID") {
			t.Fatal(body)
		}
		var doc struct {
			Base     string `xml:"BaseURL"`
			Child    string `xml:"Period>AdaptationSet>Representation>BaseURL"`
			Template struct {
				Init  string `xml:"initialization,attr"`
				Media string `xml:"media,attr"`
			} `xml:"Period>AdaptationSet>SegmentTemplate"`
		}
		if err := xml.Unmarshal([]byte(body), &doc); err != nil {
			t.Fatal(err)
		}
		prefix := strings.TrimSuffix(root, "stream.mpd") + doc.Base + doc.Child
		init := strings.ReplaceAll(doc.Template.Init, "$RepresentationID$", "h1")
		seg := strings.NewReplacer("$Time$", "87", "$Number%05d$", "00021").Replace(doc.Template.Media)
		if read(prefix+init, "", 200) != "init" || read(prefix+seg, "bytes=1-4", 206) != "test" {
			t.Fatal("bad segment")
		}
		read(prefix+"x"+init, "", 404)
		read(prefix+seg+"!bad", "", 404)
	}
}
