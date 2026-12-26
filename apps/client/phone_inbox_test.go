package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestBackgroundInboxBinding(t *testing.T) {
	for _, site := range []string{"http://site.example", "https://user@site.example", "https://site.example/?q=1", "https://site.example/#other", "https:///empty"} {
		if inboxBinding(newAPIClient(site, "session"), 0) != nil {
			t.Fatal("invalid endpoint")
		}
	}
	for _, token := range []string{"", "bad\nvalue", "bad\rvalue"} {
		if inboxBinding(newAPIClient("https://site.example", token), 0) != nil {
			t.Fatal("invalid token")
		}
	}
	session := "private-login-nonce"
	c := newAPIClient("https://site.example/path/", session)
	opt := inboxBinding(c, -1)
	target := "https://site.example/path/api/notifications"
	expected := fmt.Sprintf("%x", sha256.Sum256([]byte(target+"\n"+session)))
	b, _ := json.Marshal(opt)
	if opt["signature"] != expected || opt["count"] != 0 || opt["target"] != target || strings.Contains(string(b), session) {
		t.Fatal("background binding")
	}
	c.setToken("renewed")
	if inboxBinding(c, 1)["signature"] == expected || inboxBinding(newAPIClient("https://other.example", session), 0)["signature"] == expected {
		t.Fatal("binding reused")
	}
}
