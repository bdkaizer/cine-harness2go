package ledgerdoc

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const legacyFX = `# cine-fx Review Backlog

Intro text.

---

## Deferred

_No open deferred items._

---

## Won't fix

- keep ` + "`this`" + ` verbatim

## Resolved

### FX-1 · High · Old thing

Fixed.
`

func TestParseRenderIdempotent(t *testing.T) {
	inputs := []string{legacyFX, "# Empty\n", "", "## Resolved\n\n### Wave 1 — misc\n\n- a\n"}
	for _, in := range inputs {
		first := Parse([]byte(in)).Render()
		second := Parse(first).Render()
		if string(first) != string(second) {
			t.Fatalf("not idempotent:\n--- first\n%s\n--- second\n%s", first, second)
		}
	}
}

func TestUnmanagedSectionsPreserved(t *testing.T) {
	out := string(Parse([]byte(legacyFX)).Render())
	for _, want := range []string{"# cine-fx Review Backlog\n\nIntro text.\n\n---\n\n## Deferred", "## Won't fix\n\n- keep `this` verbatim\n\n## Resolved"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in:\n%s", want, out)
		}
	}
}

func TestDeferAndResolve(t *testing.T) {
	d := Parse([]byte(legacyFX))
	if err := d.Defer(Item{ID: "S2-1", Severity: "Actionable Minor", Title: "Tighten caps", Body: "Detail line."}); err != nil {
		t.Fatal(err)
	}
	out := string(d.Render())
	if strings.Contains(out, "_No open deferred items._") {
		t.Fatalf("placeholder not dropped:\n%s", out)
	}
	if !strings.Contains(out, "## Deferred\n\n### `S2-1` · Actionable Minor · Tighten caps\n\nDetail line.\n\n---\n") {
		t.Fatalf("unexpected deferred render:\n%s", out)
	}
	if err := d.Defer(Item{ID: "fx-1", Title: "dup"}); !errors.Is(err, ErrDuplicateID) {
		t.Fatalf("want ErrDuplicateID, got %v", err)
	}
	if err := d.Resolve("S2-1", "#25"); err != nil {
		t.Fatal(err)
	}
	if got := d.Items(SectionDeferred); len(got) != 0 {
		t.Fatalf("deferred not emptied: %+v", got)
	}
	res := d.Items(SectionResolved)
	if len(res) != 2 || res[0].ID != "S2-1" || !strings.HasSuffix(res[0].Body, "**Resolved:** `#25`") {
		t.Fatalf("unexpected resolved: %+v", res)
	}
	out = string(d.Render())
	if !strings.Contains(out, "## Deferred\n\n_No open deferred items._\n\n---\n") {
		t.Fatalf("placeholder not restored:\n%s", out)
	}
	if string(Parse([]byte(out)).Render()) != out {
		t.Fatal("render after mutation not idempotent")
	}
	if err := d.Resolve("S2-1", "#25"); !errors.Is(err, ErrItemNotFound) {
		t.Fatalf("want ErrItemNotFound, got %v", err)
	}
}

func TestDeferCreatesSectionsBeforeResolved(t *testing.T) {
	d := Parse([]byte("# T\n\n## Resolved\n\n### A · x\n"))
	if err := d.Defer(Item{ID: "B", Title: "y"}); err != nil {
		t.Fatal(err)
	}
	out := string(d.Render())
	if strings.Index(out, "## Deferred") > strings.Index(out, "## Resolved") {
		t.Fatalf("Deferred must precede Resolved:\n%s", out)
	}
	d = Parse([]byte("# T\nno trailing blank"))
	if err := d.Defer(Item{ID: "B", Title: "y"}); err != nil {
		t.Fatal(err)
	}
	if out := string(d.Render()); !strings.Contains(out, "no trailing blank\n\n## Deferred\n") {
		t.Fatalf("missing separation:\n%s", out)
	}
}

func TestValidateItemRejectsInjection(t *testing.T) {
	bad := []Item{
		{ID: "", Title: "x"},
		{ID: "../x", Title: "x"},
		{ID: "A", Title: ""},
		{ID: "A", Title: "two\nlines"},
		{ID: "A", Title: "a · b"},
		{ID: "A", Severity: "`x`", Title: "t"},
		{ID: "A", Title: "t", Body: "ok\n## Resolved\n"},
		{ID: "A", Title: "t", Body: "### fake"},
		{ID: "A", Title: "t", Body: "```go"},
		{ID: "A", Title: "t", Body: "---"},
		{ID: "A", Title: "t", Body: strings.Repeat("x", MaxBodyBytes+1)},
		{ID: "A", Title: "t", Body: "\xff"},
	}
	for i, it := range bad {
		if err := ValidateItem(it); !errors.Is(err, ErrInvalidItem) {
			t.Errorf("case %d: want ErrInvalidItem, got %v", i, err)
		}
	}
}

func TestResolveRejectsBadRef(t *testing.T) {
	d := Parse([]byte(legacyFX))
	for _, ref := range []string{"", "a b", "`x`", "-flag", strings.Repeat("a", 200)} {
		if err := d.Resolve("FX-1", ref); !errors.Is(err, ErrInvalidRef) {
			t.Errorf("ref %q: want ErrInvalidRef, got %v", ref, err)
		}
	}
}

func TestHeadingInsideFenceIgnored(t *testing.T) {
	in := "## Deferred\n\n### A · t\n\n```\n### not-an-item\n## not-a-section\n```\n"
	d := Parse([]byte(in))
	if got := d.Items(SectionDeferred); len(got) != 1 {
		t.Fatalf("fenced headings parsed as items: %+v", got)
	}
}

func newRepoTree(t *testing.T) (*Registry, string) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "cine-tools", "docs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "REVIEW_BACKLOG.md"), []byte(legacyFX), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cine-tools", "PLAN.md"), []byte("# Plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reg, err := NewRegistry(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	return reg, root
}

func TestRegistryConfinement(t *testing.T) {
	reg, root := newRepoTree(t)
	for _, repo := range []string{"../etc", "cine-fx", "unknown", ""} {
		if _, err := reg.ReadBacklog(repo); !errors.Is(err, ErrUnknownRepo) {
			t.Errorf("repo %q: want ErrUnknownRepo, got %v", repo, err)
		}
	}
	if _, err := reg.ReadFile("cine-tools", "../../x"); !errors.Is(err, ErrUnsafeLedger) {
		t.Errorf("traversal: want ErrUnsafeLedger, got %v", err)
	}
	if _, err := NewRegistry(root, []string{"a/b"}); err == nil {
		t.Error("expected invalid repo name error")
	}
	// Symlinked ledger must be refused.
	bl := filepath.Join(root, "cine-tools", "docs", "REVIEW_BACKLOG.md")
	target := filepath.Join(root, "outside.md")
	if err := os.WriteFile(target, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(bl); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, bl); err != nil {
		t.Skip("symlinks unsupported")
	}
	if _, err := reg.ReadBacklog("cine-tools"); !errors.Is(err, ErrUnsafeLedger) {
		t.Errorf("symlink: want ErrUnsafeLedger, got %v", err)
	}
}

func TestUpdateBacklogAtomic(t *testing.T) {
	reg, root := newRepoTree(t)
	ctx := context.Background()
	if err := reg.UpdateBacklog(ctx, "cine-tools", func(d *Doc) error {
		return d.Defer(Item{ID: "T-1", Severity: "Low", Title: "x"})
	}); err != nil {
		t.Fatal(err)
	}
	failErr := errors.New("boom")
	if err := reg.UpdateBacklog(ctx, "cine-tools", func(d *Doc) error {
		_ = d.Defer(Item{ID: "T-2", Title: "y"})
		return failErr
	}); !errors.Is(err, failErr) {
		t.Fatalf("want boom, got %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "cine-tools", "docs", "REVIEW_BACKLOG.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "T-1") || strings.Contains(string(data), "T-2") {
		t.Fatalf("unexpected file:\n%s", data)
	}
	if _, plan, err := reg.ReadPlan("cine-tools"); err != nil || string(plan) != "# Plan\n" {
		t.Fatalf("ReadPlan: %q %v", plan, err)
	}
}

func TestPlaceholderRegexKeepsRealIntro(t *testing.T) {
	in := "## Deferred\n\n_No items are ever deleted; see ledger._\n\n_None recorded._\n"
	d := Parse([]byte(in))
	if err := d.Defer(Item{ID: "A-1", Title: "t"}); err != nil {
		t.Fatal(err)
	}
	out := string(d.Render())
	if !strings.Contains(out, "_No items are ever deleted; see ledger._") || strings.Contains(out, "_None recorded._") {
		t.Fatalf("placeholder handling wrong:\n%s", out)
	}
}

func TestGroupingHeadingsHaveNoID(t *testing.T) {
	d := Parse([]byte("## Deferred\n\n### `W-1` · Low · real\n\n## Resolved\n\n| ID | x |\n|---|---|\n| a | b |\n\n### Wave 1 — misc\n\n- a\n"))
	if err := d.Defer(Item{ID: "Wave", Title: "not a dup"}); err != nil {
		t.Fatalf("grouping heading treated as ID: %v", err)
	}
	if err := d.Resolve("Wave", "#1"); err != nil {
		t.Fatal(err) // resolves the newly deferred item, not the grouping heading
	}
	out := string(d.Render())
	if !strings.Contains(out, "| a | b |\n\n### `Wave` · not a dup") || !strings.Contains(out, "### Wave 1 — misc\n\n- a") {
		t.Fatalf("resolved layout wrong:\n%s", out)
	}
}

func TestSymlinkedDocsDirRejected(t *testing.T) {
	reg, root := newRepoTree(t)
	outside := filepath.Join(root, "elsewhere")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outside, "REVIEW_BACKLOG.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	docs := filepath.Join(root, "cine-tools", "docs")
	if err := os.RemoveAll(docs); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, docs); err != nil {
		t.Skip("symlinks unsupported")
	}
	if _, err := reg.ReadBacklog("cine-tools"); !errors.Is(err, ErrUnsafeLedger) {
		t.Fatalf("want ErrUnsafeLedger, got %v", err)
	}
}

func TestLockDirectoryPrivate(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	dir, err := lockDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := lockDirectory(); !errors.Is(err, ErrUnsafeLedger) {
		t.Fatalf("world-writable lock dir must be rejected, got %v", err)
	}
}

func TestRegistryWithOverrideIsolatesWorkerCheckout(t *testing.T) {
	reg, root := newRepoTree(t)
	if err := os.MkdirAll(filepath.Join(root, "cine-domain", "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "cine-domain", "docs", "GLOSSARY.md"), []byte("# G\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "PLAN.md"), []byte("# Workspace Plan\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ov, err := reg.WithOverride("cine-tools", ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, plan, err := ov.ReadPlan("cine-tools"); err != nil || string(plan) != "# Workspace Plan\n" {
		t.Fatalf("override ReadPlan: %q %v", plan, err)
	}
	if g, err := ov.ReadFile("cine-domain", filepath.Join("docs", "GLOSSARY.md")); err != nil || string(g) != "# G\n" {
		t.Fatalf("sibling repo must still resolve from root: %q %v", g, err)
	}
	if _, err := reg.WithOverride("unknown", ws); !errors.Is(err, ErrUnknownRepo) {
		t.Fatalf("unknown override repo must fail: %v", err)
	}
}
