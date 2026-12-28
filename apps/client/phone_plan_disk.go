package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"time"
)

const maxPlanDisk = 4 << 20

// Cache files are scoped by site and account. A changed session credential
// makes the previous file unreadable; a cache miss always falls back to sync.
func (c *apiClient) planDisk() (string, cipher.AEAD) {
	if c.phoneCache == nil || c.phoneCache.path == "" {
		return "", nil
	}
	token := c.currentToken()
	if len(token) < 32 {
		return "", nil
	}
	path := c.phoneCache.path + ".plan"
	key, err := hkdf.Key(sha256.New, []byte(token), nil, "GoTube/plan/v1/"+filepath.Base(path), 32)
	if err != nil {
		return "", nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", nil
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return "", nil
	}
	return path, aead
}

func (c *apiClient) readPlanDisk() *cmsPlan {
	path, aead := c.planDisk()
	if aead == nil {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !recent(time.Now(), info.ModTime(), 24*time.Hour) || info.Size() > maxPlanDisk {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(f, maxPlanDisk+1))
	if err != nil || len(data) > maxPlanDisk {
		return nil
	}
	raw, err := aead.Open(nil, nil, data, nil)
	if err != nil {
		return nil
	}
	var p cmsPlan
	if json.Unmarshal(raw, &p) != nil || p.Version != 2 || !spiderDigest.MatchString(p.Revision) || p.Total <= 0 || p.Total != len(p.Sources) {
		return nil
	}
	return &p
}

func (c *apiClient) savePlanDiskLocked(p *cmsPlan) {
	if c.phoneCache == nil || p.Version != 2 || !spiderDigest.MatchString(p.Revision) {
		return
	}
	d := c.direct
	d.planWrites.Go(func() {
		path, aead := c.planDisk()
		if aead == nil {
			return
		}
		raw, err := json.Marshal(p)
		if err != nil || len(raw)+aead.Overhead() > maxPlanDisk {
			return
		}
		data := aead.Seal(nil, nil, raw, nil)
		d.mu.Lock()
		current := d.plan == p
		d.mu.Unlock()
		if current {
			_ = writePhoneFile(path, data)
		}
	})
}
