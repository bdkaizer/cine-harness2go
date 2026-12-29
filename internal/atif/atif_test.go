package atif

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fixtureDir = "../../spec/atif"

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtureDir, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReadSpecFixtures(t *testing.T) {
	ev, err := ReadDocument(bytes.NewReader(readFixture(t, "session.atif-e.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	if ev.Meta.DocumentType != DocEvents || len(ev.Records) == 0 {
		t.Fatalf("events fixture: %+v", ev.Meta)
	}
	tr, err := ReadDocument(bytes.NewReader(readFixture(t, "session.atif.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	if tr.Meta.DocumentType != DocTrajectories {
		t.Fatalf("trajectories fixture: %+v", tr.Meta)
	}
	if _, _, err := Consolidate(ev, ConsolidateOptions{}); !errors.Is(err, ErrBranchUnsupported) {
		t.Fatalf("branching fixture must be rejected, got %v", err)
	}
}

// linearFixture removes the displaced ev-5 and the branch jump on ev-6,
// leaving exactly the RFC example's winning trunk.
func linearFixture(t *testing.T) *Document {
	t.Helper()
	doc, err := ReadDocument(bytes.NewReader(readFixture(t, "session.atif-e.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	var recs []Record
	for _, r := range doc.Records {
		if r.Event != nil && r.Event.EventID == "ev-5" {
			continue
		}
		if r.Event != nil {
			r.Event.Branch = nil
		}
		recs = append(recs, r)
	}
	doc.Records = recs
	return doc
}

func asAny(t *testing.T, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestConsolidateMatchesRFCTrunk(t *testing.T) {
	meta, recs, err := Consolidate(linearFixture(t), ConsolidateOptions{CreateTime: "2026-10-30T18:00:07Z"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.DocumentType != DocTrajectories || meta.SchemaVersion != SchemaVersion {
		t.Fatalf("meta: %+v", meta)
	}
	want, err := ReadDocument(bytes.NewReader(readFixture(t, "session.atif.jsonl")))
	if err != nil {
		t.Fatal(err)
	}
	var wantTraj *Trajectory
	var wantSteps []*Step
	var wantExt []Record
	for _, r := range want.Records {
		switch {
		case r.Type == TypeTrajectory && r.TrajectoryID == "traj-1":
			wantTraj = r.Trajectory
			wantTraj.ChildTrajectoryIDs = nil // branches are out of scope
		case r.Type == TypeStep && r.TrajectoryID == "traj-1":
			wantSteps = append(wantSteps, r.Step)
		case r.Type == TypeExtension:
			wantExt = append(wantExt, r)
		}
	}
	var gotTraj *Trajectory
	var gotSteps []*Step
	var gotExt []Record
	for _, r := range recs {
		switch r.Type {
		case TypeTrajectory:
			gotTraj = r.Trajectory
		case TypeStep:
			gotSteps = append(gotSteps, r.Step)
		case TypeExtension:
			gotExt = append(gotExt, r)
		}
	}
	if g, w := asAny(t, gotTraj), asAny(t, wantTraj); !reflect.DeepEqual(g, w) {
		gj, _ := json.Marshal(gotTraj)
		wj, _ := json.Marshal(wantTraj)
		t.Fatalf("trajectory mismatch\n got: %s\nwant: %s", gj, wj)
	}
	if len(gotSteps) != len(wantSteps) {
		t.Fatalf("got %d steps, want %d", len(gotSteps), len(wantSteps))
	}
	for i := range wantSteps {
		if g, w := asAny(t, gotSteps[i]), asAny(t, wantSteps[i]); !reflect.DeepEqual(g, w) {
			gj, _ := json.Marshal(gotSteps[i])
			wj, _ := json.Marshal(wantSteps[i])
			t.Fatalf("step %d mismatch\n got: %s\nwant: %s", i+1, gj, wj)
		}
	}
	if !reflect.DeepEqual(asAny(t, gotExt), asAny(t, wantExt)) {
		t.Fatalf("extensions not passed through: %+v", gotExt)
	}

	// The written document must read back identically.
	var buf bytes.Buffer
	if err := WriteDocument(&buf, meta, recs); err != nil {
		t.Fatal(err)
	}
	back, err := ReadDocument(&buf)
	if err != nil || len(back.Records) != len(recs) {
		t.Fatalf("round trip: %v (%d records)", err, len(back.Records))
	}
}

func ev(traj, id, ts string, mut func(*Event)) Record {
	e := &Event{EventID: id, Timestamp: ts}
	mut(e)
	return Record{Type: TypeEvent, SessionID: "s", TrajectoryID: traj, Event: e}
}

func str(s string) *string { return &s }

func TestConsolidateFoldingRules(t *testing.T) {
	const ts = "2026-12-29T00:00:0%dZ"
	at := func(i int) string { return strings.Replace(ts, "%d", string(rune('0'+i)), 1) }
	doc := &Document{Meta: DocumentMeta{SchemaVersion: SchemaVersion, DocumentType: DocEvents}, Records: []Record{
		ev("t", "e0", at(0), func(e *Event) { e.Trajectory = &Trajectory{Agent: &AgentMetadata{Name: "worker"}} }),
		ev("t", "e1", at(1), func(e *Event) {
			e.Step = &Step{Source: SourceAgent, Content: []ContentPart{{Text: str("Hel")}}}
		}),
		ev("t", "e2", at(2), func(e *Event) { // R7 coalesce + text folding
			e.Step = &Step{Source: SourceAgent, Content: []ContentPart{{Text: str("lo")}}}
		}),
		ev("t", "e3", at(3), func(e *Event) { // new standalone action joins open step
			e.Action = &Action{ActionID: "a1", Name: "send", Canonical: &CanonicalAction{MessageSend: &CanonicalMessageSend{ChannelID: "main"}}}
		}),
		ev("t", "e4", at(4), func(e *Event) { // R2 output + error -> sticky errored
			e.Action = &Action{ActionID: "a1", Output: []ContentPart{{Text: str("x")}}, Error: &ErrorInfo{Message: "boom"},
				Canonical: &CanonicalAction{MessageSend: &CanonicalMessageSend{MessageID: "7"}}}
		}),
		ev("t", "e5", at(5), func(e *Event) { // R9 metrics-only attaches to current step
			e.Step = &Step{Source: SourceAgent, Metrics: &StepMetrics{InputTokens: ptr(int64(10))}, StopReason: "tools"}
		}),
		ev("t", "e6", at(6), func(e *Event) { // R10 new agent step, no metrics -> cost omitted
			e.Step = &Step{Source: SourceAgent, Content: []ContentPart{{Text: str("done")}}, StopReason: "errored", Metrics: &StepMetrics{InputTokens: ptr(int64(5))}}
		}),
		ev("t", "e6", at(6), func(e *Event) { e.Step = &Step{Source: SourceUser} }), // duplicate ID ignored
	}}
	_, recs, err := Consolidate(doc, ConsolidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var steps []*Step
	var traj *Trajectory
	for _, r := range recs {
		if r.Step != nil {
			steps = append(steps, r.Step)
		}
		if r.Trajectory != nil {
			traj = r.Trajectory
		}
	}
	if len(steps) != 2 {
		t.Fatalf("want 2 steps, got %d", len(steps))
	}
	s1 := steps[0]
	if len(s1.Content) != 2 || *s1.Content[0].Text != "Hello" || s1.Content[1].ActionID != "a1" || s1.Content[1].Type != "action" {
		t.Fatalf("content folding wrong: %s", mustJSON(s1.Content))
	}
	a := s1.Actions[0]
	if a.Errored == nil || !*a.Errored || a.Canonical.Type != "message_send" || a.Canonical.MessageSend.ChannelID != "main" || a.Canonical.MessageSend.MessageID != "7" {
		t.Fatalf("action merge wrong: %s", mustJSON(a))
	}
	if strings.Join(a.EventIDs, ",") != "e3,e4" || strings.Join(s1.EventIDs, ",") != "e1,e2,e3,e5" {
		t.Fatalf("event ids wrong: %v / %v", a.EventIDs, s1.EventIDs)
	}
	if s1.StopReason != "tools" || *s1.Metrics.InputTokens != 10 || s1.EndTime != at(5) {
		t.Fatalf("R9 wrong: %s", mustJSON(s1))
	}
	if traj.Status != "failed" || *traj.FinalMetrics.TotalInputTokens != 15 || traj.FinalMetrics.TotalCostUSD != nil || *traj.FinalMetrics.TotalLLMCalls != 2 {
		t.Fatalf("derived trajectory wrong: %s", mustJSON(traj))
	}
}

func mustJSON(v any) string {
	raw, _ := json.Marshal(v)
	return string(raw)
}

func TestConsolidateRequiresAgent(t *testing.T) {
	doc := &Document{Meta: DocumentMeta{SchemaVersion: SchemaVersion, DocumentType: DocEvents}, Records: []Record{
		ev("t", "e1", "2026-12-29T00:00:00Z", func(e *Event) { e.Step = &Step{Source: SourceUser, Content: []ContentPart{{Text: str("hi")}}} }),
	}}
	if _, _, err := Consolidate(doc, ConsolidateOptions{}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("want ErrInvalidRecord, got %v", err)
	}
}

func TestReadDocumentRules(t *testing.T) {
	meta := `{"type":"meta","meta":{"schema_version":"ATIF-v2.0","document_type":"events"}}`
	evLine := `{"type":"event","trajectory_id":"t","event":{"event_id":"e1","timestamp":"2026-12-29T00:00:00Z","step":{"source":"user"}}}`
	cases := []struct {
		name, in string
		wantErr  error
		records  int
	}{
		{"torn tail ignored", meta + "\n" + evLine + "\n" + `{"type":"ev`, nil, 1},
		{"repeated meta ok", meta + "\n" + evLine + "\n" + meta + "\n", nil, 1},
		{"headerless events", evLine + "\n", nil, 1},
		{"unknown row skipped", meta + "\n" + `{"type":"future","x":1}` + "\n", nil, 0},
		{"bad version", strings.Replace(meta, "v2.0", "v1.8", 1) + "\n", ErrUnsupportedVersion, 0},
		{"corrupt middle", meta + "\n{bad\n" + evLine + "\n", ErrInvalidRecord, 0},
		{"empty", "", ErrInvalidRecord, 0},
		{"too long", meta + "\n" + strings.Repeat("x", MaxLineBytes+10) + "\n", ErrLineTooLong, 0},
	}
	for _, c := range cases {
		doc, err := ReadDocument(strings.NewReader(c.in))
		if c.wantErr != nil {
			if !errors.Is(err, c.wantErr) {
				t.Errorf("%s: want %v, got %v", c.name, c.wantErr, err)
			}
			continue
		}
		if err != nil || len(doc.Records) != c.records {
			t.Errorf("%s: err=%v records=%d", c.name, err, len(doc.Records))
		}
	}
}

func TestValidateEventRejects(t *testing.T) {
	ok := func(e *Event) { e.Step = &Step{Source: SourceUser} }
	bad := []Record{
		ev("t", "", "2026-12-29T00:00:00Z", ok),
		ev("t", "e", "yesterday", ok),
		ev("../t", "e", "2026-12-29T00:00:00Z", ok),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) { ok(e); e.Branch = json.RawMessage(`{}`) }),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) { ok(e); e.Action = &Action{ActionID: "a"} }),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) {}),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) { e.Step = &Step{Source: "robot"} }),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) { e.Step = &Step{Source: SourceUser, StepID: ptr(1)} }),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) {
			e.Action = &Action{ActionID: "a", Output: []ContentPart{{ActionID: "b"}}}
		}),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) {
			e.Step = &Step{Source: SourceUser, Content: []ContentPart{{Text: str("a"), ActionID: "b"}}}
		}),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) {
			ok(e)
			e.Extensions = Extensions{"bad ns": json.RawMessage(`{}`)}
		}),
		ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) {
			ok(e)
			e.Extensions = Extensions{"com.x": json.RawMessage(`[1]`)}
		}),
	}
	for i, r := range bad {
		if err := ValidateEvent(r); err == nil {
			t.Errorf("case %d accepted: %s", i, mustJSON(r))
		}
	}
}

func TestJournalAppendReopenAndTornTail(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.atif-e.jsonl")
	j, err := OpenJournal(path, JournalOptions{CreateTime: "2026-12-29T00:00:00Z", Sync: true})
	if err != nil {
		t.Fatal(err)
	}
	rec := ev("t", "e1", "2026-12-29T00:00:01Z", func(e *Event) { e.Step = &Step{Source: SourceUser} })
	if err := j.AppendEvent(rec); err != nil {
		t.Fatal(err)
	}
	if err := j.AppendEvent(rec); !errors.Is(err, ErrDuplicateEvent) {
		t.Fatalf("want duplicate, got %v", err)
	}
	if err := j.AppendExtension("s", "t", ExtensionPayload{Namespace: "com.bdkaizer.charness.lease", Data: json.RawMessage(`{"owner":"n1"}`)}); err != nil {
		t.Fatal(err)
	}
	if err := j.AppendExtension("", "", ExtensionPayload{Namespace: "x", Data: json.RawMessage(`"no"`)}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("want invalid extension, got %v", err)
	}
	if err := j.Close(); err != nil || j.Close() != nil {
		t.Fatal("close not idempotent")
	}
	if err := j.AppendEvent(rec); err == nil {
		t.Fatal("append after close must fail")
	}
	// Simulate a crash mid-write.
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(`{"type":"event","traj`); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	j, err = OpenJournal(path, JournalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.AppendEvent(rec); !errors.Is(err, ErrDuplicateEvent) {
		t.Fatalf("reopened journal must remember e1, got %v", err)
	}
	if err := j.AppendEvent(ev("t", "e2", "2026-12-29T00:00:02Z", func(e *Event) { e.Step = &Step{Source: SourceUser} })); err != nil {
		t.Fatal(err)
	}
	_ = j.Close()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := ReadDocument(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("journal unreadable after torn-tail recovery: %v\n%s", err, data)
	}
	if len(doc.Records) != 3 || doc.Meta.CreateTime != "2026-12-29T00:00:00Z" {
		t.Fatalf("unexpected journal: %+v", doc)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode %v", st.Mode().Perm())
	}
}

func TestJournalRejectsTrajectoriesDocument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.jsonl")
	if err := os.WriteFile(path, readFixture(t, "session.atif.jsonl"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJournal(path, JournalOptions{}); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("want ErrInvalidRecord, got %v", err)
	}
}

func TestJournalSingleWriterLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "j.atif-e.jsonl")
	j1, err := OpenJournal(path, JournalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := OpenJournal(path, JournalOptions{}); !errors.Is(err, ErrJournalBusy) {
		t.Fatalf("second writer must be refused, got %v", err)
	}
	_ = j1.Close()
	j2, err := OpenJournal(path, JournalOptions{})
	if err != nil {
		t.Fatalf("reopen after close: %v", err)
	}
	_ = j2.Close()
}

func TestMetricsValidationAndCostRounding(t *testing.T) {
	neg := int64(-1)
	nan := math.NaN()
	huge := 2e9
	for i, m := range []*StepMetrics{{InputTokens: &neg}, {CostUSD: &nan}, {CostUSD: &huge}} {
		r := ev("t", "e", "2026-12-29T00:00:00Z", func(e *Event) { e.Step = &Step{Source: SourceAgent, Metrics: m} })
		if err := ValidateEvent(r); !errors.Is(err, ErrInvalidRecord) {
			t.Errorf("case %d accepted", i)
		}
	}
	a, b := 0.1, 0.2
	fm := rollup([]*Step{{Metrics: &StepMetrics{CostUSD: &a}}, {Metrics: &StepMetrics{CostUSD: &b}}}, "", "")
	if *fm.TotalCostUSD != 0.3 {
		t.Fatalf("cost rounding: %v", *fm.TotalCostUSD)
	}
}

func TestReadDocumentFileSizeCap(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.jsonl")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(MaxJournalBytes + 1); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()
	if _, err := ReadDocumentFile(path); !errors.Is(err, ErrInvalidRecord) {
		t.Fatalf("oversize file must be rejected: %v", err)
	}
}
