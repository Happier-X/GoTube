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

func downloadRelease(ctx context.Context, m releaseManifest, reset bool, progress func(string, int64)) (string, error) {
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
	sources := rankReleaseSources(ctx, mirror, m)
	var lastErr error
	for i, source := range sources {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		client := mirror
		switch {
		case source.address == websiteAPKURL:
			client = updateClient(websiteDownloadHost)
		case source.index == 0:
			client = updateClient(githubUpdateHost)
		}
		file, err := os.OpenFile(part, os.O_RDWR|os.O_CREATE, 0600)
		if err != nil {
			return "", err
		}
		err = downloadFromSource(ctx, client, m, source, file, progress, i+1 < len(sources), 15*time.Second)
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
func downloadFromSource(ctx context.Context, client *http.Client, m releaseManifest, source releaseProbe, file *os.File, progress func(string, int64), hasBackup bool, window time.Duration) error {
	req, stop := context.WithTimeout(ctx, 5*time.Minute)
	defer stop()
	if !hasBackup {
		info, err := file.Stat()
		if err != nil {
			return err
		}
		err = fetchReleaseAPK(req, client, m, source, file, progress)
		// On the last route, recover once from a bad partial file or rejected range.
		if req.Err() == nil && info.Size() >= probeBytes && info.Size() < m.Size &&
			(errors.Is(err, errResumeInvalid) || errors.Is(err, errUpdateIntegrity)) {
			if err := file.Truncate(0); err != nil {
				return err
			}
			return fetchReleaseAPK(req, client, m, source, file, progress)
		}
		return err
	}
	timer := time.AfterFunc(window, stop)
	defer timer.Stop()
	var checkpoint int64
	return fetchReleaseAPK(req, client, m, source, file, func(host string, total int64) {
		if checkpoint == 0 || total-checkpoint >= probeBytes {
			timer.Reset(window)
			checkpoint = total
		}
		progress(host, total)
	})
}
