package main

import (
	"reflect"
	"testing"
)

func TestAndroidHomeDefaultSections(t *testing.T) {
	sections := visibleHomeSections(normalizeHomeModules(nil))
	want := []homeSection{
		{"hotTvShows", "电视剧热播", "/browse/tv"},
		{"hotMovies", "电影热播", "/browse/movie"},
		{"hotVarietyShows", "综艺热播", "/browse/show"},
		{"hotAnime", "动漫热播", "/browse/anime"},
		{"hotDocumentary", "纪录片热播", "/browse/doc"},
		{"hotDuanju", "短剧热播", "/short-drama"},
	}
	if !reflect.DeepEqual(sections, want) {
		t.Fatalf("sections = %#v", sections)
	}
}

func TestAndroidHomeImportLayout(t *testing.T) {
	modules, ok := decodeHomeModules(`[
  {"id":"hotMovies","enabled":false,"order":2},
  {"id":"unknown","enabled":true,"order":0},
  {"id":"hotDuanju","enabled":true,"order":1},
  {"id":"hotMovies","enabled":true,"order":4}
 ]`)
	if !ok || len(modules) != 6 || modules[0].ID != "hotDuanju" || modules[1].Enabled {
		t.Fatalf("layout = %#v, %v", modules, ok)
	}
	sections := visibleHomeSections(modules)
	if len(sections) != 5 || sections[0].id != "hotDuanju" || sections[1].id != "hotTvShows" {
		t.Fatalf("visible = %#v", sections)
	}
	for _, invalid := range []string{"", "null", "{}", "[broken]"} {
		if _, ok := decodeHomeModules(invalid); ok {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

func TestSourceSearchVideosRoute(t *testing.T) {
	if got := catalogVideoPath(sourceSearchEndpoint, "one/two", "17", 2, false); got != "/api/source-search/videos?categoryId=17&page=2&source=one%2Ftwo" {
		t.Fatalf("path = %q", got)
	}
	if got := catalogVideoPath(sourceSearchEndpoint, "source", "", 1, false); got != "" {
		t.Fatalf("path without category = %q", got)
	}
}
