package tvbox

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

func TestEngineControlOwner(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/unexpected", 302)
			return
		}
		fmt.Fprint(w, "https://cdn.example/video.mp4@Headers={\"Referer\":\"https://ref.example/\"}")
	}))
	defer server.Close()
	c := Client{media: engineControlHTTP(os.Getpid())}
	target, h, err := c.fetchDwnzControl(t.Context(), server.URL+"/proxy?type=dwnz", nil)
	if err != nil || target != "https://cdn.example/video.mp4" || h["Referer"] != "https://ref.example/" {
		t.Fatal(target, h, err)
	}
	if _, _, err = c.fetchDwnzControl(t.Context(), server.URL+"/redirect", nil); err == nil {
		t.Fatal("redirect accepted")
	}
	c.media = engineControlHTTP(os.Getpid() + 1)
	if _, _, err = c.fetchDwnzControl(t.Context(), server.URL+"/proxy?type=dwnz", nil); err == nil || calls.Load() != 2 {
		t.Fatal("query sent to a different process", calls.Load(), err)
	}
}
