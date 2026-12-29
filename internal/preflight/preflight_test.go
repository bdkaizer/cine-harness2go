package preflight

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

type fakeGraph struct {
	impacts map[string]Impact
	err     error
	calls   []string
}

func (f *fakeGraph) Impact(_ context.Context, symbol string, depth int) (Impact, error) {
	f.calls = append(f.calls, symbol)
	if f.err != nil {
		return Impact{}, f.err
	}
	return f.impacts[symbol], nil
}

func n(name, file string) Node {
	return Node{Name: name, Kind: "function", FilePath: file, StartLine: 1}
}

func graph() *fakeGraph {
	return &fakeGraph{impacts: map[string]Impact{
		"OpenJournal": {Affected: []Node{
			n("OpenJournal", "cine-harness2go/internal/atif/document.go"),
			n("journal", "cine-harness2go/internal/mailbox/node.go"),
			n("TestJournal", "cine-harness2go/internal/atif/atif_test.go"),
		}},
		"Beat": {Affected: []Node{
			n("Beat", "cine-harness2go/internal/mailbox/node.go"),
			n("runNodeCmd", "cine-harness2go/cmd/charness2go/cmd_node.go"),
		}},
		"Attitude.Validate": {Affected: []Node{
			n("Validate", "cine-domain/pkg/cine/attitude.go"),
			n("Validate", "cine-domain/pkg/cine/scene.go"),
			n("Load", "staged/internal/unit/load.go"),
		}},
		"Lonely": {Affected: []Node{n("Lonely", "cine-tools/internal/x/x.go")}},
	}}
}

func TestAnalyzeRadiusSizeTruncationAndCrossRepo(t *testing.T) {
	ctx := context.Background()
	r, err := Analyze(ctx, graph(), Task{ID: "a", Repo: "cine-harness2go", Seeds: []string{"OpenJournal"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Files, []string{"cine-harness2go/internal/atif/document.go", "cine-harness2go/internal/mailbox/node.go"}) ||
		len(r.TestFiles) != 1 || r.Size != "S" || r.CrossRepo || r.Degraded || r.Warning != "" {
		t.Fatalf("report: %+v", r)
	}
	r, err = Analyze(ctx, graph(), Task{ID: "b", Repo: "cine-domain", Seeds: []string{"Attitude.Validate"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if !r.CrossRepo || !reflect.DeepEqual(r.Repos, []string{"cine-domain", "staged"}) || len(r.Ambiguous) != 1 || r.Warning == "" {
		t.Fatalf("cross-repo/ambiguous report: %+v", r)
	}
	r, _ = Analyze(ctx, graph(), Task{ID: "c", Repo: "cine-fx", Seeds: []string{"Lonely"}}, 1)
	if !strings.Contains(r.Warning, "outside target repo") {
		t.Fatalf("expected outside-repo warning: %+v", r)
	}

	// Verify report file truncation preserves Size and sets TruncatedFiles/TruncatedTestFiles.
	var huge []Node
	for i := range 100 {
		huge = append(huge,
			n("fn", fmt.Sprintf("r/pkg/f%03d.go", i)),
			n("TestFn", fmt.Sprintf("r/pkg/f%03d_test.go", i)),
		)
	}
	fg := &fakeGraph{impacts: map[string]Impact{"Hub": {Affected: huge}}}
	r, err = Analyze(ctx, fg, Task{ID: "hub", Repo: "r", Seeds: []string{"Hub"}}, 1)
	if err != nil {
		t.Fatal(err)
	}
	if r.Size != "L" || len(r.Files) != MaxReportFiles || r.TruncatedFiles != 100-MaxReportFiles ||
		len(r.TestFiles) != MaxReportFiles || r.TruncatedTestFiles != 100-MaxReportFiles {
		t.Fatalf("truncation wrong: size=%s files=%d+%d tests=%d+%d",
			r.Size, len(r.Files), r.TruncatedFiles, len(r.TestFiles), r.TruncatedTestFiles)
	}
}

func TestAnalyzeValidationAndDegrade(t *testing.T) {
	ctx := context.Background()
	bad := []Task{
		{ID: "x"},
		{ID: "x", Seeds: []string{"-rf"}},
		{ID: "x", Seeds: []string{"a b"}},
		{ID: "x", Seeds: []string{"a..b"}},
		{ID: "x", Seeds: []string{"a."}},
		{ID: "x", Seeds: []string{"a.b.c"}},
		{ID: "x", Seeds: make([]string, MaxSeeds+1)},
	}
	for i, tk := range bad {
		if _, err := Analyze(ctx, graph(), tk, 1); !errors.Is(err, ErrInvalid) {
			t.Errorf("case %d (%v): want ErrInvalid, got %v", i, tk.Seeds, err)
		}
	}
	if _, err := Analyze(ctx, graph(), Task{ID: "x", Seeds: []string{"A"}}, MaxDepth+1); !errors.Is(err, ErrInvalid) {
		t.Fatal("depth bound not enforced")
	}
	longErr := strings.Repeat("é", 200)
	r, err := Analyze(ctx, &fakeGraph{err: errors.New(longErr)}, Task{ID: "x", Seeds: []string{"A"}}, 1)
	if err != nil || !r.Degraded || r.Size != "unknown" || len(r.Warning) > maxWarningBytes || !utf8.ValidString(r.Warning) {
		t.Fatalf("degraded report: %+v %v", r, err)
	}
	r, err = Analyze(ctx, nil, Task{ID: "x", Seeds: []string{"A"}}, 1)
	if err != nil || !r.Degraded {
		t.Fatalf("nil graph must degrade: %+v %v", r, err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Analyze(cctx, &fakeGraph{err: errors.New("killed")}, Task{ID: "x", Seeds: []string{"A"}}, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation must propagate: %v", err)
	}
}

func TestPlanLanesTransitiveAndFailClosedSerialisation(t *testing.T) {
	// Transitive overlap chain t1(a,b) -- t3(b,d) -- t4(d), disjoint from t2(c).
	known := []Report{
		{TaskID: "t1", Files: []string{"r/a.go", "r/b.go"}},
		{TaskID: "t2", Files: []string{"r/c.go"}},
		{TaskID: "t3", Files: []string{"r/b.go", "r/d.go"}},
		{TaskID: "t4", Files: []string{"r/d.go"}, CrossRepo: true},
	}
	lanes := Plan(known)
	want := [][]string{{"t1", "t3", "t4"}, {"t2"}}
	if len(lanes) != len(want) {
		t.Fatalf("lanes: %+v", lanes)
	}
	for i, w := range want {
		if !reflect.DeepEqual(lanes[i].Tasks, w) {
			t.Fatalf("lane %d: %v want %v", i, lanes[i].Tasks, w)
		}
	}
	if lanes[0].Reason != "overlapping files" || !lanes[0].CrossRepo || lanes[1].Reason != "" {
		t.Fatalf("lane metadata: %+v", lanes)
	}

	// Fail-closed: adding a degraded task serialises the entire batch into 1 lane.
	withDegraded := append(append([]Report(nil), known...), Report{TaskID: "t5", Degraded: true})
	dLanes := Plan(withDegraded)
	if len(dLanes) != 1 || !reflect.DeepEqual(dLanes[0].Tasks, []string{"t1", "t2", "t3", "t4", "t5"}) ||
		!strings.Contains(dLanes[0].Reason, "unavailable") || !dLanes[0].CrossRepo {
		t.Fatalf("degraded batch must fail closed into 1 lane: %+v", dLanes)
	}

	// Fail-closed: truncated non-test file radius also serialises the batch.
	withTruncated := []Report{
		{TaskID: "t1", Files: []string{"r/a.go"}, TruncatedFiles: 10},
		{TaskID: "t2", Files: []string{"r/c.go"}},
	}
	tLanes := Plan(withTruncated)
	if len(tLanes) != 1 || !reflect.DeepEqual(tLanes[0].Tasks, []string{"t1", "t2"}) ||
		!strings.Contains(tLanes[0].Reason, "truncated") {
		t.Fatalf("truncated batch must fail closed into 1 lane: %+v", tLanes)
	}

	if got := Plan(nil); len(got) != 0 {
		t.Fatalf("empty plan: %+v", got)
	}
}

const samplePatch = `From abc Mon Sep 17 00:00:00 2001
Subject: x

diff --git a/internal/atif/document.go b/internal/atif/document.go
--- a/internal/atif/document.go
+++ b/internal/atif/document.go
@@ -10,6 +10,7 @@ func OpenJournal(path string, opts JournalOptions) (*Journal, error) {
+	x := 1
@@ -40,3 +41,9 @@ func (j *Journal) AppendEvent(rec Record) error {
+func (s *Set[T]) Add(v T) {}
+func helper() {}
diff --git a/dir with spaces/spaced.go b/dir with spaces/spaced.go
--- a/dir with spaces/spaced.go
+++ b/dir with spaces/spaced.go
@@ -1,2 +1,3 @@
+func SpacedFunc() {}
diff --git a/internal/old/deleted.go b/internal/old/deleted.go
--- a/internal/old/deleted.go
+++ /dev/null
@@ -1,3 +0,0 @@
-func DeletedFunc() {}
diff --git a/internal/atif/atif_test.go b/internal/atif/atif_test.go
--- a/internal/atif/atif_test.go
+++ b/internal/atif/atif_test.go
@@ -1,1 +1,2 @@ func TestX(t *testing.T) {
+func TestY(t *testing.T) {}
diff --git a/README.md b/README.md
--- a/README.md
+++ b/README.md
@@ -1 +1 @@ func NotGo() {
`

func TestSymbolsFromPatch(t *testing.T) {
	got := SymbolsFromPatch([]byte(samplePatch))
	want := []string{"OpenJournal", "Journal.AppendEvent", "Set.Add", "helper", "SpacedFunc", "DeletedFunc"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if got := SymbolsFromPatch(nil); len(got) != 0 {
		t.Fatal("empty patch must yield no symbols")
	}
}

func TestJudgeContextBoundsUTF8AndCancellation(t *testing.T) {
	ctx := context.Background()
	out := JudgeContext(ctx, graph(), []byte(samplePatch))
	if !strings.Contains(out, "`OpenJournal` ← journal (cine-harness2go/internal/mailbox/node.go:1)") || strings.Contains(out, "OpenJournal (") {
		t.Fatalf("judge context: %s", out)
	}
	if JudgeContext(ctx, nil, []byte(samplePatch)) != "" || JudgeContext(ctx, graph(), []byte("nothing")) != "" {
		t.Fatal("expected empty context")
	}
	// Multi-byte UTF-8 runes around maxJudgeBytes boundary must remain valid UTF-8.
	g := &fakeGraph{impacts: map[string]Impact{}}
	for _, s := range []string{"OpenJournal", "Journal.AppendEvent"} {
		var deps []Node
		for i := range 200 {
			deps = append(deps, n("Caller←"+strings.Repeat("α", i%7), "repo/some/really/long/path/file.go"))
		}
		g.impacts[s] = Impact{Affected: deps}
	}
	clipped := JudgeContext(ctx, g, []byte(samplePatch))
	if len(clipped) > maxJudgeBytes+32 || !strings.Contains(clipped, "[truncated]") || !utf8.ValidString(clipped) {
		t.Fatalf("judge context not bounded/valid UTF-8: len=%d valid=%v", len(clipped), utf8.ValidString(clipped))
	}

	// Cancelled ctx stops immediately without querying remaining symbols.
	fg := graph()
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if got := JudgeContext(cctx, fg, []byte(samplePatch)); got != "" || len(fg.calls) != 0 {
		t.Fatalf("cancelled JudgeContext queried graph: calls=%v out=%q", fg.calls, got)
	}
}

func TestCLIGraphAgainstFakeBinaryAndOverflow(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "spannercg")
	script := "#!/bin/sh\n" +
		`if [ "$7" = "--" ] && [ "$8" = "Good" ]; then echo '{"symbol":"Good","depth":2,"affected":[{"name":"Good","kind":"function","filePath":"r/a.go","startLine":3}]}'; exit 0; fi` + "\n" +
		`if [ "$7" = "--" ] && [ "$8" = "Flood" ]; then dd if=/dev/zero bs=1048576 count=5 2>/dev/null; exit 0; fi` + "\n" +
		"echo boom >&2; exit 4\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	g := CLIGraph{Bin: bin, ProjectPath: dir}
	imp, err := g.Impact(context.Background(), "Good", 2)
	if err != nil || len(imp.Affected) != 1 || imp.Affected[0].FilePath != "r/a.go" {
		t.Fatalf("impact: %+v %v", imp, err)
	}
	if _, err := g.Impact(context.Background(), "Flood", 2); err == nil {
		t.Fatal("oversized stdout must fail closed")
	}
	if _, err := g.Impact(context.Background(), "Bad", 2); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("want CLI error, got %v", err)
	}
	for _, c := range []struct {
		g   CLIGraph
		sym string
		d   int
	}{{g, "-x", 1}, {g, "Good", 0}, {CLIGraph{Bin: bin}, "Good", 1}} {
		if _, err := c.g.Impact(context.Background(), c.sym, c.d); !errors.Is(err, ErrInvalid) {
			t.Errorf("want ErrInvalid for %+v", c)
		}
	}
	if _, err := ParseImpact([]byte("{bad")); !errors.Is(err, ErrInvalid) {
		t.Fatal("bad JSON must be rejected")
	}
}
