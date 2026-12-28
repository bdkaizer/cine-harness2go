package godev

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifyEnvScrubsSecretsAndDeduplicatesGOPROXY(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "super-secret-token")
	t.Setenv("GOPROXY", "https://proxy.golang.org,direct")

	env := verifyEnv(true, t.TempDir())
	goproxyCount := 0
	for _, kv := range env {
		if strings.HasPrefix(kv, "GEMINI_API_KEY=") {
			t.Fatalf("verifyEnv leaked secret env var: %s", kv)
		}
		if strings.HasPrefix(kv, "GOPROXY=") {
			goproxyCount++
			if kv != "GOPROXY=off" {
				t.Fatalf("unexpected GOPROXY entry: %s", kv)
			}
		}
	}
	if goproxyCount != 1 {
		t.Fatalf("GOPROXY count = %d, want 1", goproxyCount)
	}
}

func TestExtractBundleFromWorkspaceTarSkipsNonRegularEntries(t *testing.T) {
	tmp := t.TempDir()
	tarPath := filepath.Join(tmp, "ws.tar.gz")
	f, err := os.Create(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	gzw := gzip.NewWriter(f)
	tw := tar.NewWriter(gzw)
	// Add a symlink named demo.bundle (must be ignored).
	if err := tw.WriteHeader(&tar.Header{
		Name:     "demo.bundle",
		Typeflag: tar.TypeSymlink,
		Linkname: "/etc/passwd",
		Mode:     0o777,
	}); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gzw.Close()
	_ = f.Close()

	_, err = ExtractBundleFromWorkspaceTar(tarPath, "demo", filepath.Join(tmp, "out.bundle"))
	if err == nil {
		t.Fatalf("expected error when archive only has symlink demo.bundle")
	}
}
