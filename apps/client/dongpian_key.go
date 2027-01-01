package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/atomicfile"
)

var errDPStorage = errors.New("无法访问本机安全存储，请重新授权或仅本次使用")

func (p vodProfile) dpKeyFile() string {
	return filepath.Join(p.dir, "dongpian-key.v1")
}

func (p vodProfile) dpKey(ctx context.Context) (string, error) {
	if p.dir == "" {
		return "", errDPStorage
	}
	sealed, err := os.ReadFile(p.dpKeyFile())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil || len(sealed) == 0 || len(sealed) > 16384 {
		return "", errDPStorage
	}
	plain, err := dpProtect(ctx, filepath.Base(p.dir), sealed, false)
	if err != nil || len(plain) == 0 || len(plain) > 4096 {
		return "", errDPStorage
	}
	return string(plain), nil
}

func (p vodProfile) saveDPKey(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	if p.dir == "" || len(key) == 0 || len(key) > 4096 {
		return errDPStorage
	}
	sealed, err := dpProtect(ctx, filepath.Base(p.dir), []byte(key), true)
	if err != nil || len(sealed) == 0 || ctx.Err() != nil {
		return errDPStorage
	}
	if atomicfile.Write(p.dpKeyFile(), sealed, 0600) != nil {
		return errDPStorage
	}
	return nil
}

func (p vodProfile) forgetDPKey() error {
	if p.dir == "" {
		return errDPStorage
	}
	if err := os.Remove(p.dpKeyFile()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errDPStorage
	}
	return nil
}
