package main

import (
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"net/http"
	"testing"
)

func TestLibraryBoundary(t *testing.T) {
	for _, bad := range []string{"http://media.example", "https://a:b@media.example/dav", "https://media.example/dav?token=a", "https://127.0.0.1/dav", "https://192.168.1.1/dav", "file:///data"} {
		if _, err := publicLibrary(bad, tvbox.RemoteWebDAV); err == nil {
			t.Fatal(bad)
		}
	}
	for _, kind := range []tvbox.RemoteKind{tvbox.RemoteWebDAV, tvbox.RemoteOpenList} {
		lib, err := publicLibrary("https://media.example/dav/", kind)
		if err != nil {
			t.Fatal(err)
		}
		client := newCMSHTTP()
		client.Transport = updateRoundTrip(func(r *http.Request) (res *http.Response, err error) {
			defer func() { res.Request = r }()
			if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.URL.Host != "media.example" {
				t.Fatal(r.URL)
			}
			if kind == tvbox.RemoteWebDAV {
				if r.Method != "PROPFIND" || r.Header.Get("Depth") != "1" {
					t.Fatal(r.Method)
				}
				return updateResponse(207, `<multistatus xmlns="DAV:"><response><href>/dav/Movie.mp4</href></response><response><href>/dav/Movie.srt</href></response></multistatus>`), nil
			}
			if r.Method != "POST" {
				t.Fatal(r.Method)
			}
			if r.URL.Path == "/dav/api/fs/get" {
				return updateResponse(200, `{"code":200,"data":{"raw_url":"https://media.example/dav/Movie.mp4"}}`), nil
			}
			return updateResponse(200, `{"code":200,"data":{"total":2,"content":[{"name":"Movie.mp4"},{"name":"Movie.srt"}]}}`), nil
		})
		page := libraryPage{lib: lib, dir: "/"}
		if _, err = page.fetch(t.Context(), client, ""); err != nil || len(page.items) != 1 {
			t.Fatal(kind, err, page.items)
		}
		media, err := page.fetch(t.Context(), client, page.items[0].Path)
		if err != nil || media.media != "https://media.example/dav/Movie.mp4" || len(media.tracks) != 1 {
			t.Fatal(kind, err, media)
		}
	}
}
