package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
	"github.com/egoist/mygo"
)

// Keep the endpoint and its credentials together in the system secret store.
// The profile directory's basename is the stable site/account hash.
type syncDAVConfig struct {
	Base, User, Password string
}

func syncDAVKey(dir string) string { return "tvbox-sync-" + filepath.Base(dir) }

func (c syncDAVConfig) validate() error {
	_, err := publicLibrary(c.Base, tvbox.RemoteWebDAV)
	u, parseErr := url.Parse(c.Base)
	if err != nil || parseErr != nil || strings.Contains(c.Base, "#") || !libraryPath(u.Path) ||
		strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return errors.New("请填写已有的公网 HTTPS WebDAV 目录，不含账号、参数、端口或片段")
	}
	if !(libraryLogin{User: c.User, Password: c.Password}).valid(tvbox.RemoteWebDAV) {
		return errors.New("请输入有效的 WebDAV 用户名和密码")
	}
	return nil
}

func (c syncDAVConfig) save(store discoverSecrets, dir string) error {
	if err := c.validate(); err != nil {
		return err
	}
	b, err := json.Marshal(c)
	if err != nil || store.Set(syncDAVKey(dir), b) != nil {
		return errors.New("系统安全存储不可用，可仅在本次使用")
	}
	return nil
}

func loadSyncDAV(store discoverSecrets, dir string) (syncDAVConfig, error) {
	var c syncDAVConfig
	b, err := store.Get(syncDAVKey(dir))
	if errors.Is(err, mygo.ErrSecretNotFound) {
		return c, errors.New("当前站点和账号尚未保存 WebDAV 连接")
	}
	if err != nil || json.Unmarshal(b, &c) != nil || c.validate() != nil {
		return syncDAVConfig{}, errors.New("无法读取已保存的 WebDAV 连接")
	}
	return c, nil
}

type syncDAV struct {
	config syncDAVConfig
	dir    string
	client *http.Client
}

func newSyncDAV(c syncDAVConfig, dir string) syncDAV {
	// Dedicated, public-address-only transport. Never use the site's cookies,
	// proxy or redirect policy when sending WebDAV authorization.
	client := newCMSHTTP()
	client.Timeout = time.Minute
	return syncDAV{c, dir, client}
}

type syncDAVVersion struct {
	exists bool
	etag   string
}

func (v syncDAVVersion) writable() bool {
	if !v.exists {
		return true
	}
	// A weak validator cannot be used with If-Match. Accept one strong tag.
	tag := v.etag
	if len(tag) < 2 || tag[0] != '"' || tag[len(tag)-1] != '"' {
		return false
	}
	for i := 1; i < len(tag)-1; i++ {
		if tag[i] < 0x21 || tag[i] == '"' || tag[i] == 0x7f {
			return false
		}
	}
	return true
}

func (d syncDAV) request(ctx context.Context, method string, raw []byte, version syncDAVVersion) (*http.Response, error) {
	if err := d.config.validate(); err != nil {
		return nil, err
	}
	endpoint := strings.TrimRight(d.config.Base, "/") + "/gotube-" + syncDAVKey(d.dir) + ".json"
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, errors.New("WebDAV 地址无效")
	}
	req.SetBasicAuth(d.config.User, d.config.Password)
	req.Header.Set("Cache-Control", "no-store, no-cache")
	req.Header.Set("Accept-Encoding", "identity")
	if method == http.MethodPut {
		if len(raw) == 0 || len(raw) > tvbox.BackupMaxBytes {
			return nil, errors.New("备份为空或超过 8 MiB")
		}
		if !version.writable() {
			return nil, errors.New("云端未返回强 ETag，为避免覆盖其他设备的更改，已停止上传")
		}
		req.Header.Set("Content-Type", "application/json")
		if version.exists {
			req.Header.Set("If-Match", version.etag)
		} else {
			req.Header.Set("If-None-Match", "*")
		}
	}
	res, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("WebDAV 请求失败，请检查连接后重新预览")
	}
	return res, nil
}

func syncDAVError(status int) error {
	switch status {
	case 401, 403:
		return errors.New("WebDAV 认证失败或没有权限")
	case 409, 412:
		return errors.New("云端版本有变化或目录不存在，请检查目录并重新预览")
	}
	return errors.New("WebDAV 操作失败，请检查目录地址和访问权限，不支持重定向")
}

func (d syncDAV) get(ctx context.Context) ([]byte, syncDAVVersion, error) {
	res, err := d.request(ctx, http.MethodGet, nil, syncDAVVersion{})
	if err != nil {
		return nil, syncDAVVersion{}, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return nil, syncDAVVersion{}, nil
	}
	if res.StatusCode != http.StatusOK {
		return nil, syncDAVVersion{}, syncDAVError(res.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, tvbox.BackupMaxBytes+1))
	if err != nil || len(raw) == 0 || len(raw) > tvbox.BackupMaxBytes {
		return nil, syncDAVVersion{}, errors.New("无法读取云端备份，文件须非空且不超过 8 MiB")
	}
	return raw, syncDAVVersion{true, res.Header.Get("ETag")}, nil
}

func (d syncDAV) put(ctx context.Context, raw []byte, version syncDAVVersion) error {
	res, err := d.request(ctx, http.MethodPut, raw, version)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusNoContent:
		return nil
	}
	return syncDAVError(res.StatusCode)
}

// Bind both the payload and the precondition to the same preview. No local
// writes are allowed before the server has accepted this version.
func (d *syncDraft) upload(ctx context.Context, p vodProfile, w *tvbox.Store, merge bool) (tvbox.State, error) {
	defer d.remote.client.CloseIdleConnections()
	local, err := syncSnapshot(p, w)
	if err != nil {
		return tvbox.State{}, err
	}
	raw := local
	if merge {
		raw, err = syncMerge(local, d.raw)
		if err != nil {
			return tvbox.State{}, err
		}
	}
	if err = d.remote.put(ctx, raw, d.version); err != nil || !merge {
		return tvbox.State{}, err
	}
	// Avoid holding the local store lock over network I/O. Playback or a
	// second page may have edited the profile while the upload was in flight.
	current, err := syncSnapshot(p, w)
	if err != nil || !bytes.Equal(local, current) || ctx.Err() != nil {
		return tvbox.State{}, errors.New("云端已更新，本机数据可能有变化，已暂停本机写入，请重新预览并同步")
	}
	state, err := syncRestore(p, w, raw, syncAll)
	if err != nil {
		return tvbox.State{}, errors.New("云端已更新，本机合并未完成，请重新预览并检查本机存储")
	}
	return state, nil
}
