package mediarelay

import (
	"encoding/xml"
	"strings"
	"testing"
)

func TestDASHSegmentListAndBase(t *testing.T) {
	const src = "https://example.test/media/v.mpd"
	route := New(nil, src, nil, func(s string) bool { return strings.HasPrefix(s, "https://example.test/") })
	data, err := route.rewriteMPD([]byte(`<MPD><Period><AdaptationSet>
 <Representation><BaseURL>movie.mp4?a=1&amp;b=2</BaseURL><SegmentBase indexRange="30-100"/></Representation>
 <Representation><SegmentList><Initialization sourceURL="/init.mp4"/><SegmentURL media="segment.m4s" index="i"/><SegmentURL media="http://localhost/bad"/></SegmentList></Representation>
 </AdaptationSet></Period></MPD>`), src)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Reps []struct {
			Base string `xml:"BaseURL"`
			List struct {
				Init struct {
					URL string `xml:"sourceURL,attr"`
				} `xml:"Initialization"`
				Seg []struct {
					Media string `xml:"media,attr"`
					Index string `xml:"index,attr"`
				} `xml:"SegmentURL"`
			} `xml:"SegmentList"`
		} `xml:"Period>AdaptationSet>Representation"`
	}
	if err := xml.Unmarshal(data, &doc); err != nil || len(doc.Reps) != 2 {
		t.Fatal(err, string(data))
	}
	list := doc.Reps[1].List
	if len(list.Seg) != 2 {
		t.Fatal(string(data))
	}
	for leaf, want := range map[string]string{
		doc.Reps[0].Base:  "https://example.test/media/movie.mp4?a=1&b=2",
		list.Init.URL:     "https://example.test/init.mp4",
		list.Seg[0].Media: "https://example.test/media/segment.m4s",
		list.Seg[0].Index: "https://example.test/media/i",
		list.Seg[1].Media: "",
	} {
		if got := route.dashTarget(leaf); got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
}

func TestDASHInvalidManifest(t *testing.T) {
	route := New(nil, "", nil, nil)
	for _, raw := range []string{"", "<html/>", "<MPD><Period></MPD>", "<MPD/><MPD/>", "<MPD><BaseURL><bad/></BaseURL></MPD>", `<MPD xml:base="other/"/>`} {
		if _, err := route.rewriteMPD([]byte(raw), "https://example.test/"); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}
