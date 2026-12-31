package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/lounge"
)

func TestLocalGrant(t *testing.T) {
	for _, cmd := range []string{"javac", "jar", "java"} {
		if _, err := exec.LookPath(cmd); err != nil {
			t.Skip("JDK required")
		}
	}
	dir := t.TempDir()
	engine := filepath.Join(dir, "engine")
	jars := filepath.Join(dir, "jars")
	for _, path := range []string{engine, jars} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("javac", "-d", engine, "../../testdata/spider/LocalEngineProbe.java").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	if out, err := exec.Command("jar", "--create", "--file", filepath.Join(engine, "companion-service.jar"), "--main-class", "LocalEngineProbe", "-C", engine, "LocalEngineProbe.class").CombinedOutput(); err != nil {
		t.Fatal(string(out), err)
	}
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte("fixture jar")))
	config := fmt.Sprintf(`{"sites":[{"id":"fixture","name":"Demo","spider":"Demo","sha256":"%s"}]}`, digest)
	if err := os.WriteFile(filepath.Join(dir, "catalog.json"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	jar := filepath.Join(jars, digest+".jar")
	if err := os.WriteFile(jar, []byte("wrong"), 0600); err != nil {
		t.Fatal(err)
	}
	cat := &lounge.Catalog{}
	if stop, err := configure(dir, cat); err == nil {
		stop()
		t.Fatal("wrong JAR accepted")
	}
	if err := os.WriteFile(jar, []byte("fixture jar"), 0600); err != nil {
		t.Fatal(err)
	}
	stop, err := configure(dir, cat)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	source := cat.Sources[0]
	reader, err := source.Open(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	page, err := reader.Search(t.Context(), source.Site, "fixture", 1)
	if err != nil || len(page.Items) != 1 || page.Items[0].Title != "fixture" {
		t.Fatal(page, err)
	}
}
