package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

func releaseInstallArgs(release releaseManifest, path string) map[string]any {
	return map[string]any{"path": path, "size": release.Size, "sha256": release.SHA256, "version": release.Version, "versionCode": release.VersionCode}
}

func readUpdateDevice(ctx context.Context) (updateDevice, error) {
	var d updateDevice
	req, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	err := mygo.Native(moonAndroidPlugin).Call(req, "releaseUpdateDevice", nil, &d)
	if err != nil || d.Build <= 0 || !filepath.IsAbs(d.Directory) {
		return d, errors.New("无法读取正式版安装信息")
	}
	return d, nil
}

func releaseFileValid(ctx context.Context, path string, m releaseManifest) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || stat.Size() != m.Size {
		return false
	}
	hash := sha256.New()
	buf := make([]byte, 128*1024)
	for ctx.Err() == nil {
		n, err := f.Read(buf)
		hash.Write(buf[:n])
		if err == io.EOF {
			return hex.EncodeToString(hash.Sum(nil)) == m.SHA256
		}
		if err != nil {
			return false
		}
	}
	return false
}

func validateUpdate(ctx context.Context, path string, m releaseManifest) error {
	verify, stop := context.WithTimeout(ctx, 35*time.Second)
	defer stop()
	return mygo.Native(moonAndroidPlugin).Call(verify, "releaseUpdateValidate", releaseInstallArgs(m, path), nil)
}

func cachedRelease(ctx context.Context, d updateDevice, m releaseManifest) string {
	path := filepath.Join(d.Directory, "release.apk")
	if m.valid() && m.VersionCode > d.Build && releaseFileValid(ctx, path, m) && validateUpdate(ctx, path, m) == nil {
		return path
	}
	return ""
}

func downloadRelease(ctx context.Context, m releaseManifest, reset bool, status func(string), progress func(string, int64)) (string, error) {
	d, err := readUpdateDevice(ctx)
	if err != nil {
		return "", err
	}
	if !m.valid() || m.VersionCode <= d.Build {
		return "", errUpdateManifest
	}
	if err = os.MkdirAll(d.Directory, 0700); err != nil {
		return "", err
	}
	dest := filepath.Join(d.Directory, "release.apk")
	part := filepath.Join(d.Directory, m.SHA256+".part.apk")
	if reset {
		if err := os.Remove(part); err != nil && !os.IsNotExist(err) {
			return "", err
		}
	} else if path := cachedRelease(ctx, d, m); path != "" {
		return path, nil
	}
	// Only remove obsolete partial downloads owned by this updater.
	entries, _ := os.ReadDir(d.Directory)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".part.apk") && name != filepath.Base(part) && sha256Hex.MatchString(strings.TrimSuffix(name, ".part.apk")) && !entry.IsDir() {
			_ = os.Remove(filepath.Join(d.Directory, name))
		}
	}
	finish := func() (string, error) {
		status("正在校验安装包…")
		if err := validateUpdate(ctx, part, m); err != nil {
			return "", err
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err := os.Rename(part, dest); err != nil {
			return "", err
		}
		return dest, nil
	}
	if releaseFileValid(ctx, part, m) {
		return finish()
	}
	mirror := updateClient(nil)
	direct := updateClient(githubUpdateHost)
	defer direct.CloseIdleConnections()
	defer mirror.CloseIdleConnections()
	probeCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	status("正在测速，优先使用最快可用线路…")
	sources := releaseRoutes(probeCtx, direct, mirror, m)
	attempts := 0
	var lastErr error
	for source := range sources {
		attempts++
		if attempts == 1 {
			status("正在连接下载线路…")
		} else {
			status("正在切换下载线路…")
		}
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		client := mirror
		switch {
		case source.address == websiteAPKURL:
			client = updateClient(websiteDownloadHost)
		case source.index == 0:
			client = direct
		}
		file, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return "", err
		}
		err = downloadFromSource(ctx, client, m, source, file, progress, sources, 8*time.Second)
		closeErr := file.Close()
		if closeErr != nil {
			return "", closeErr
		}
		if err == nil {
			return finish()
		}
		var diskErr *os.PathError
		if errors.As(err, &diskErr) {
			return "", err
		}
		lastErr = err
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if lastErr != nil {
		return "", lastErr
	}
	return "", errors.New("没有可用的下载线路")
}

// Measure new bytes only. A saved partial file must not count as progress.
func downloadFromSource(ctx context.Context, client *http.Client, m releaseManifest, source releaseProbe, file *os.File, progress func(string, int64), backups <-chan releaseProbe, window time.Duration) error {
	req, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	// Probe results may arrive after the first connection starts.
	first := time.AfterFunc(window/2, func() {
		if len(backups) > 0 {
			stop()
		}
	})
	defer first.Stop()
	idle := time.AfterFunc(20*time.Second, stop)
	defer idle.Stop()
	var checkpoint int64
	report := func(host string, total int64) {
		first.Stop()
		if len(backups) == 0 {
			idle.Reset(20 * time.Second)
		} else if checkpoint == 0 || total-checkpoint >= probeBytes {
			idle.Reset(window)
			checkpoint = total
		}
		progress(host, total)
	}
	info, err := file.Stat()
	if err != nil {
		return err
	}
	err = fetchReleaseAPK(req, client, m, source, file, report)
	// Recover once from a corrupt partial file or rejected range on the last route.
	if len(backups) == 0 && req.Err() == nil && info.Size() >= probeBytes && info.Size() < m.Size &&
		(errors.Is(err, errResumeInvalid) || errors.Is(err, errUpdateIntegrity)) {
		if err := file.Truncate(0); err != nil {
			return err
		}
		idle.Reset(20 * time.Second)
		return fetchReleaseAPK(req, client, m, source, file, report)
	}
	return err
}
