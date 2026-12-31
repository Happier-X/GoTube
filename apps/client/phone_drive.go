package main

import (
	"net/url"
	"regexp"
	"strings"
)

// Keep the share only in the active playback request. Error text must never
// include the share ID, extraction code, or other query parameters.
type driveShare struct {
	provider, link string
}

// Official entry points only. The subscription cannot supply a login URL.
var driveHomes = []driveShare{
	{"夸克网盘", "https://pan.quark.cn/"},
	{"UC 网盘", "https://drive.uc.cn/"},
	{"阿里云盘", "https://www.alipan.com/"},
	{"百度网盘", "https://pan.baidu.com/"},
	{"115 网盘", "https://115.com/"},
}

func (d driveShare) Error() string {
	return d.provider + "返回了分享页，暂时无法直接播放"
}

var drivePath = regexp.MustCompile(`^/s/[A-Za-z0-9_-]{1,128}(/folder/[A-Za-z0-9_-]{1,128})?/?$`)
var driveCode = regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)

func parseDriveShare(raw string) (driveShare, bool) {
	if len(raw) > 8192 {
		return driveShare{}, false
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawPath != "" || !drivePath.MatchString(u.Path) {
		return driveShare{}, false
	}
	host := strings.ToLower(u.Host)
	var name string
	switch host {
	case "pan.quark.cn":
		name = "夸克网盘"
	case "drive.uc.cn":
		name = "UC 网盘"
	case "www.alipan.com", "www.aliyundrive.com", "alipan.com", "aliyundrive.com":
		name = "阿里云盘"
	case "pan.baidu.com":
		name = "百度网盘"
	case "115.com":
		name = "115 网盘"
	default:
		return driveShare{}, false
	}
	target := url.URL{Scheme: "https", Host: host, Path: u.Path}
	query := url.Values{}
	for _, k := range []string{"pwd", "passcode"} {
		if v := u.Query().Get(k); driveCode.MatchString(v) {
			query.Set(k, v)
		}
	}
	target.RawQuery = query.Encode()
	return driveShare{name, target.String()}, true
}

func (reply playbackReply) shareError() error {
	for _, raw := range reply.urls {
		clean, _ := splitInlineHeaders(raw)
		if share, ok := parseDriveShare(clean); ok {
			return share
		}
	}
	return nil
}
