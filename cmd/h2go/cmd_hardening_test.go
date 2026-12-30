package main

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/bdkaizer/cine-harness2go/internal/config"
)

func TestCLIHardeningSubcommands(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "charness.db")
	backupDir := filepath.Join(tmp, "backups")

	cfg := config.DefaultProjectConfig()
	cfg.Runtime.DBPath = dbPath
	cfg.Runtime.DBBackupDir = backupDir
	cfgPath := filepath.Join(tmp, "charness.json")
	if err := config.SaveProjectConfig(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	// 1. db status + db backup
	var out, errBuf bytes.Buffer
	if code := dispatch(ctx, []string{"db", "status", "--config", cfgPath, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("db status exit=%d stderr=%s", code, errBuf.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := dispatch(ctx, []string{"db", "backup", "--config", cfgPath, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("db backup exit=%d stderr=%s", code, errBuf.String())
	}

	// 2. gemvm status (empty)
	out.Reset()
	errBuf.Reset()
	if code := dispatch(ctx, []string{"gemvm", "status", "--config", cfgPath, "--db", dbPath}, strings.NewReader(""), &out, &errBuf); code != 0 {
		t.Fatalf("gemvm status exit=%d stderr=%s", code, errBuf.String())
	}

	// 3. web refuses non-loopback bind without --allow-remote
	out.Reset()
	errBuf.Reset()
	if code := dispatch(ctx, []string{"web", "--config", cfgPath, "--addr", "0.0.0.0:8787"}, strings.NewReader(""), &out, &errBuf); code == 0 {
		t.Fatalf("expected non-zero exit for non-loopback web bind without --allow-remote")
	}
	if !strings.Contains(errBuf.String(), "loopback") {
		t.Fatalf("expected loopback error, got %q", errBuf.String())
	}
}
