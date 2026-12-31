package tvbox

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Optional integration check with an official package and live release metadata.
func TestManagedEngineOfficialPackage(t *testing.T) {
	source := os.Getenv("GOTUBE_TEST_ENGINE_ZIP")
	if source == "" {
		t.Skip("set GOTUBE_TEST_ENGINE_ZIP for official package verification")
	}
	rpc, c := NewManagedEngine(filepath.Join(t.TempDir(), "engine"))
	defer rpc.Close()
	st, err := c.InstallCompanion(t.Context(), source, nil)
	if err != nil || !st.Installed || st.PackageVersion == "" || st.JavaPath == "" {
		t.Fatalf("official package: %+v %v", st, err)
	}
}

func TestManagedEngineManualInstall(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "engine")
	rpc, c := NewManagedEngine(dir)
	defer rpc.Close()
	jar := engineTestJar(t, "approved")
	archive := buildZip(t, map[string]string{
		"release/" + companionJar: jar,
		"release/SOURCE.txt":      "xiugou-tv v2.0.0",
	})
	source := writeFile(t, filepath.Join(root, "本机引擎 包.ZIP"), string(archive))
	manifest := fmt.Sprintf(`{"version":"2.0.0","packages":{%q:{"url":"https://example.invalid/engine.zip","sha256":"%x"}}}`,
		runtime.GOOS+"-"+runtime.GOARCH, sha256.Sum256(archive))
	c.api.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != engineManifestURL || r.Method != http.MethodGet {
			return nil, fmt.Errorf("unexpected request %s %s", r.Method, r.URL)
		}
		return &http.Response{StatusCode: 200, Request: r, Body: io.NopCloser(strings.NewReader(manifest))}, nil
	})
	// Both rejected and cancelled upgrades must leave the existing package intact.
	old := engineTestJar(t, "previous")
	oldPath := writeFile(t, filepath.Join(dir, companionJar), old)
	writeFile(t, filepath.Join(dir, "SOURCE.txt"), "xiugou-tv v1.0.0")
	c.ConfigureCompanion(dir, "", "")
	assertOld := func() {
		t.Helper()
		b, err := os.ReadFile(oldPath)
		if err != nil || string(b) != old {
			t.Fatalf("previous engine was modified: %v", err)
		}
		if st := c.CompanionStatus(); !st.Installed || st.PackageVersion != "1.0.0" {
			t.Fatalf("previous status lost: %+v", st)
		}
		if files, err := filepath.Glob(filepath.Join(root, ".engine-*")); err != nil || len(files) > 0 {
			t.Fatal("unexpected leftovers", files, err)
		}
	}
	other := buildZip(t, map[string]string{companionJar: engineTestJar(t, "different")})
	bad := writeFile(t, filepath.Join(root, "different.zip"), string(other))
	if _, err := c.InstallCompanion(t.Context(), bad, nil); err == nil || !strings.Contains(err.Error(), "不完整") {
		t.Fatalf("valid ZIP with mismatched digest: %v", err)
	}
	assertOld()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := c.InstallCompanion(ctx, source, func(int64, int64) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled install: %v", err)
	}
	assertOld()
	var done, total int64
	st, err := c.InstallCompanion(t.Context(), source, func(n, size int64) {
		done, total = n, size
		if n == size {
			// Changing the original after copying must not affect extraction.
			writeFile(t, source, string(other))
		}
	})
	if err != nil || !st.Installed || st.PackageVersion != "2.0.0" || done != int64(len(archive)) || total != done {
		t.Fatalf("install: %+v, %d/%d, %v", st, done, total, err)
	}
	if b, err := os.ReadFile(oldPath); err != nil || string(b) != jar {
		t.Fatalf("installer extracted something other than the verified copy: %v", err)
	}
}
