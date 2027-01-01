package mediarelay

import (
	"strings"
	"testing"
)

func TestVODPlaylistAds(t *testing.T) {
	const start = "#EXTM3U\n#EXTINF:10,\na.ts\n"
	const end = "#EXTINF:10,\nb.ts\n#EXT-X-ENDLIST\n"
	const split = "#EXT-X-DISCONTINUITY\n"
	for _, ad := range []string{
		"#EXT-X-CUE-OUT:5\n#EXTINF:5,\nclip.ts\n#EXT-X-CUE-IN\n",
		"#EXTINF:5,\n#EXT-X-CUE-OUT\nclip.ts\n#EXT-X-CUE-IN\n",
		"#EXT-X-GAP\n#EXTINF:5,\n%61ds/clip.ts?sig=a\n",
		"#EXT-X-DATERANGE:ID=\"ad-1\",CLASS=\"ad\"\n#EXTINF:5,\nclip.ts\n",
		split + "#EXTINF:3,\nclip.ts\n" + split,
	} {
		if got := filterVODPlaylist(start + ad + end); got != start+split+end {
			t.Errorf("%q => %q", ad, got)
		}
	}
	const ad = "#EXTINF:5,\nad2.ts\n"
	for _, tag := range []string{"#EXT-X-KEY:METHOD=AES-128", "#EXT-X-MAP:URI=\"init\"", "#EXT-X-BYTERANGE:1", "#EXT-X-PART:DURATION=1", "#EXT-X-SKIP:SKIPPED-SEGMENTS=2", "#EXT-X-STREAM-INF:BANDWIDTH=5", "#EXT-X-CUE-OUT", "#EXT-X-CUE-IN", "#EXTINF:2,"} {
		body := start + tag + "\n" + ad + end
		if filterVODPlaylist(body) != body {
			t.Error(tag)
		}
	}
	for _, body := range []string{start + ad, start + strings.Repeat(ad, 5) + end, start + "#EXTINF:5,\nhttps://ads.example/ad2fb08e.ts?redirect=/ads/\n" + end, start + "#EXTINF:5,\nads/../film.ts\n" + end, start + split + "#EXTINF:8,\nclip.ts\n" + split + end} {
		if filterVODPlaylist(body) != body {
			t.Error(body)
		}
	}
}
