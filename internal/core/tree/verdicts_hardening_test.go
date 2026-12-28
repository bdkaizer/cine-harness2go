package tree

import (
	"os"
	"path/filepath"
	"testing"
)

func TestGraderVerdictsScannedInGoAndTypeScriptFiles(t *testing.T) {
	for _, rel := range []string{"scripts/helper.go", "scripts/plugin.ts", "scripts/check.rs"} {
		tr := Tree{
			rel: `// leaked "pass_rate": 1.0`,
		}
		if err := AssertTreeHasNoGraderVerdicts(tr); err == nil {
			t.Fatalf("AssertTreeHasNoGraderVerdicts(%s) = nil, want error", rel)
		}

		tmp := t.TempDir()
		p := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(tr[rel]), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AssertDirHasNoGraderVerdicts(tmp); err == nil {
			t.Fatalf("AssertDirHasNoGraderVerdicts(%s) = nil, want error", rel)
		}
	}
}
