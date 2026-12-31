package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestDriveCompanionOrigins(t *testing.T) {
	for _, home := range driveHomes {
		if companionHome(home) != home.link || companionHost(home.provider, home.link) == "" {
			t.Fatal(home.provider)
		}
		share, ok := parseDriveShare(home.link + "s/sample?pwd=test")
		if !ok || companionHome(share) != home.link {
			t.Fatal(home.provider)
		}
		for _, other := range driveHomes {
			if home != other && (companionHost(other.provider, home.link) != "" || companionHome(driveShare{other.provider, share.link}) != "") {
				t.Error("provider crossover")
			}
		}
	}
	for _, raw := range []string{"http://pan.quark.cn/", "https://pan.quark.cn.evil.example/", "https://pan.quark.cn:443/", "https://user@pan.quark.cn/", "mygo://localhost/", "https://evil.example/", "https://pan.quark.cn/\\example"} {
		if companionHost("夸克网盘", raw) != "" {
			t.Error(raw)
		}
	}
	if companionHost("夸克网盘", "https://account.quark.cn/login") == "" || companionHome(driveShare{"夸克网盘", "https://account.quark.cn/login"}) != "" {
		t.Fatal("a login redirect must not be accepted as initial target")
	}
}
func TestDriveCompanionResult(t *testing.T) {
	const video = "content://com.moontvplus.phone.gotube.drive/12345678-1234-4123-b123-123456789abc"
	var played, retried, released int
	play := func(string) { played++ }
	retry := func() { retried++ }
	release := func(string) { released++ }
	for _, v := range []string{"", "cancel", "content://other/1234", "https://pan.quark.cn/", "retry?url=anything"} {
		dispatchDriveResult(v, true, play, retry, release)
	}
	dispatchDriveResult("retry", false, play, retry, release)
	dispatchDriveResult("retry", true, play, nil, release)
	dispatchDriveResult(video, false, play, retry, release)
	if played != 0 || retried != 0 || released != 1 {
		t.Fatal(played, retried, released)
	}
	dispatchDriveResult("retry", true, play, retry, release)
	dispatchDriveResult(video, true, play, retry, release)
	if played != 1 || retried != 1 || released != 1 {
		t.Fatal(played, retried, released)
	}
}
func TestDriveDownloadRules(t *testing.T) {
	for provider, host := range map[string]string{"夸克网盘": "dl.quark.cn", "百度网盘": "file.baidupcs.com", "UC 网盘": "dl.ucweb.com", "115 网盘": "files.115cdn.com", "阿里云盘": "cdn.alipan.net"} {
		if driveDownloadHost(provider, "https://"+host+"/f.mp4?file=1") != host {
			t.Fatal(host)
		}
		for _, bad := range []string{"http://" + host + "/f", "https://" + host + ".example/f", "https://user@" + host + "/f", "https://" + host + "/f#redirect", "https://" + host + ":80/f", "https://127.0.0.1/file"} {
			if driveDownloadHost(provider, bad) != "" {
				t.Fatal(bad)
			}
		}
	}
	for _, tc := range []struct {
		code                int
		content, mime, data string
		ok                  bool
	}{{206, "bytes 0-0/150", "video/mp4", "a", true}, {206, "bytes 0-0/8", "application/octet-stream", "x", true}, {200, "", "video/mp4", "a", false}, {302, "", "video/mp4", "a", false}, {206, "bytes 0-0/0", "video/mp4", "a", false}, {206, "bytes 0-0/12", "text/html", "a", false}, {206, "bytes 0-0/12", "video/mp4", "ab", false}} {
		hc := &http.Client{Transport: updateRoundTrip(func(r *http.Request) (*http.Response, error) {
			if r.Header.Get("Range") != "bytes=0-0" || r.Header.Get("Cookie") != "" || r.Header.Get("Authorization") != "" {
				t.Fatal("unexpected request")
			}
			return &http.Response{StatusCode: tc.code, Header: http.Header{"Content-Type": {tc.mime}, "Content-Range": {tc.content}}, Body: io.NopCloser(strings.NewReader(tc.data))}, nil
		})}
		if checkDriveDownload(t.Context(), hc, "https://dl.quark.cn/video") != tc.ok {
			t.Error(tc)
		}
	}
}
func TestDriveWebButtonRequiresCurrentAccount(t *testing.T) {
	a := &app{api: &apiClient{token: "test"}}
	allowed := false
	count := 0
	tt := newTestUI(t, func() {
		ui.Column().Children(func() {
			a.driveWebButton("打开官网", driveHomes[0], func() bool { return allowed }, func() { count++ })
		})
	}, 520, 750)
	defer tt.Close()
	click := func(label string) {
		if tt.Click(label) != nil {
			t.Fatal(tt.Texts())
		}
		tt.Advance(time.Second)
	}
	click("打开官网")
	if tt.HasText("关闭本次配对") {
		t.Fatal("revoked")
	}
	allowed = true
	click("打开官网")
	click("关闭本次配对")
	a.api = &apiClient{token: "other"}
	click("打开官网")
	if count != 0 || tt.HasText("关闭本次配对") {
		t.Fatal("stale action")
	}
}
