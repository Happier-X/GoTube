//go:build ignore

// Run from apps/client. Seed MyGo's content-addressed native cache from
// the checkout, or check that packaged libraries match the same manifest.
package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

func check(err error) {
	if err != nil {
		panic(err)
	}
}

func main() {
	const root = "internal/boxaudio"
	const name = "libgotube_audio.so"
	var manifest struct {
		Libraries []struct {
			Files map[string]struct{ Name, SHA256 string }
		}
	}
	data, err := os.ReadFile(root + "/mygo-plugin.json")
	check(err)
	check(json.Unmarshal(data, &manifest))
	cache, err := os.UserCacheDir()
	check(err)
	for arch, abi := range map[string]string{"arm64": "arm64-v8a", "amd64": "x86_64"} {
		key := "android-" + arch
		f := manifest.Libraries[0].Files[key]
		lib, err := os.ReadFile(filepath.Join(root, key, name))
		check(err)
		sum := sha256.Sum256(lib)
		if f.Name != name || fmt.Sprintf("%x", sum) != f.SHA256 {
			panic("audio manifest mismatch: " + key)
		}
		if len(os.Args) == 1 {
			dir := filepath.Join(cache, "mygo", "natives", f.SHA256)
			check(os.MkdirAll(dir, 0755))
			dst := filepath.Join(dir, name)
			if old, err := os.ReadFile(dst); err != nil || sha256.Sum256(old) != sum {
				check(os.WriteFile(dst, lib, 0644))
			}
			fmt.Println("Verified local decoder", abi)
		}
		for _, file := range os.Args[1:] {
			bundle, err := zip.OpenReader(file)
			check(err)
			prefix := ""
			if strings.HasSuffix(file, ".aab") {
				prefix = "base/"
			}
			entry, err := bundle.Open(prefix + "lib/" + abi + "/" + name)
			check(err)
			packed, err := io.ReadAll(io.LimitReader(entry, int64(len(lib)+1)))
			check(err)
			check(entry.Close())
			check(bundle.Close())
			if sha256.Sum256(packed) != sum {
				panic("packaged decoder mismatch: " + abi)
			}
			fmt.Println(filepath.Base(file), abi, "OK")
		}
	}
}
