package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestDPKeyProfileIsolation(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	a, b := vodProfile{dir: filepath.Join(root, "alice")}, vodProfile{dir: filepath.Join(root, "bob")}
	if key, err := a.dpKey(ctx); err != nil || key != "" {
		t.Fatal("unexpected initial key")
	}
	const fixture = "fixture-authorized-key"
	if err := a.saveDPKey(ctx, fixture); err != nil {
		t.Fatal(err)
	}
	sealed, err := os.ReadFile(a.dpKeyFile())
	if err != nil || bytes.Contains(sealed, []byte(fixture)) {
		t.Fatal("unprotected key")
	}
	if err := b.saveDPKey(ctx, "other"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b.dpKeyFile(), sealed, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.dpKey(ctx); err == nil {
		t.Fatal("accepted copied ciphertext")
	}
	if err := a.saveDPKey(ctx, " "); err == nil {
		t.Fatal("accepted blank key")
	}
	if key, err := a.dpKey(ctx); err != nil || key != fixture {
		t.Fatal("old key lost")
	}
	if err := a.saveDPKey(ctx, "replacement"); err != nil {
		t.Fatal(err)
	}
	if key, err := a.dpKey(ctx); err != nil || key != "replacement" {
		t.Fatal("replacement missing")
	}
	if a.forgetDPKey() != nil || a.forgetDPKey() != nil {
		t.Fatal("forget failed")
	}
	if key, err := a.dpKey(ctx); err != nil || key != "" {
		t.Fatal("key not removed")
	}
}
