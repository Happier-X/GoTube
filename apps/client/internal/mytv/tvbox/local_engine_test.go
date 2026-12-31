package tvbox

import "testing"

func TestGoTubeLocalRPC(t *testing.T) {
	fake := newFakeCompanion(t)
	c := newCompanionClient(t, Config{})
	c.ConfigureCompanion("", "", fake.srv.URL)
	engine := LocalEngine{client: c}
	site := spiderSite
	site.Jar = "http://127.0.0.1:50001/test.jar"
	for _, op := range []string{"home", "homeVod", "category", "search", "detail", "play"} {
		if data, err := engine.Invoke(t.Context(), site, op, "movie", "2\n{}"); err != nil || data == "" {
			t.Fatal(op, err)
		}
	}
	cat := fake.lastCall("categoryContent")
	if cat["pg"] != "2" || cat["extend"] != "{}" || cat["tid"] != "movie" {
		t.Fatal(cat)
	}
	site.Jar = "https://example.org/remote.jar"
	if _, err := engine.Invoke(t.Context(), site, "play", "movie", "flag"); err == nil {
		t.Fatal("untrusted jar accepted")
	}
}
