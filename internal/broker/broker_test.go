package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

type memLog struct {
	mu   sync.Mutex
	envs []Envelope
	fail error
}

func (m *memLog) Append(_ context.Context, env Envelope) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.envs = append(m.envs, env)
	return nil
}

func fixedNow() time.Time { return time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC) }

func newBroker(t *testing.T, cfg Config) *Broker {
	t.Helper()
	if cfg.SessionID == "" {
		cfg.SessionID = "sess-1"
	}
	cfg.Now = fixedNow
	b, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func run(t *testing.T, b *Broker) (context.CancelFunc, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()
	return cancel, done
}

func stop(t *testing.T, cancel context.CancelFunc, done chan error) {
	t.Helper()
	cancel()
	if err := <-done; err != nil {
		t.Error(err)
	}
}

func TestRegisterDuringRunAndCancelledSend(t *testing.T) {
	b := newBroker(t, Config{Log: &memLog{}})
	_, _ = b.Register("orch", RoleOrchestrator)
	cancel, done := run(t, b)
	w2, err := b.Register("w2", RoleWorker)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Send(context.Background(), Envelope{From: "orch", To: "w2", Kind: KindTask}); err != nil {
		t.Fatal(err)
	}
	if env := <-w2; env.To != "w2" {
		t.Fatalf("late-registered agent not reachable: %+v", env)
	}
	ctx, c2 := context.WithCancel(context.Background())
	c2()
	if err := b.Send(ctx, Envelope{From: "orch", To: "w2", Kind: KindTask}); !errors.Is(err, context.Canceled) {
		t.Fatalf("pre-cancelled send: %v", err)
	}
	stop(t, cancel, done)
}

func TestRouteDeliverAndLogOrdering(t *testing.T) {
	log := &memLog{}
	b := newBroker(t, Config{Log: log, QueueSize: 2})
	if _, err := b.Register("orch", RoleOrchestrator); err != nil {
		t.Fatal(err)
	}
	w1, err := b.Register("w1", RoleWorker)
	if err != nil {
		t.Fatal(err)
	}
	cancel, done := run(t, b)
	ctx := context.Background()
	if err := b.Send(ctx, Envelope{From: "orch", To: "w1", Kind: KindTask, Ref: "ev-1", Body: json.RawMessage(`{"task":"S2-1"}`)}); err != nil {
		t.Fatal(err)
	}
	got := <-w1
	if got.ID != "sess-1-00000001" || got.Seq != 1 || got.FromRole != RoleOrchestrator || got.ToRole != RoleWorker || !got.SentAt.Equal(fixedNow()) {
		t.Fatalf("envelope fields wrong: %+v", got)
	}
	if len(log.envs) != 1 || log.envs[0].ID != got.ID {
		t.Fatalf("log must contain delivered envelope: %+v", log.envs)
	}
	// Back-pressure: fill the 2-slot inbox, third send fails without logging.
	for i := range 2 {
		if err := b.Send(ctx, Envelope{From: "orch", To: "w1", Kind: KindControl}); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if err := b.Send(ctx, Envelope{From: "orch", To: "w1", Kind: KindControl}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("want ErrQueueFull, got %v", err)
	}
	if len(log.envs) != 3 {
		t.Fatalf("rejected envelope must not be logged: %d", len(log.envs))
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	n := 0
	for range w1 { // inbox closed on shutdown after draining
		n++
	}
	if n != 2 {
		t.Fatalf("drained %d, want 2", n)
	}
	if err := b.Send(ctx, Envelope{From: "orch", To: "w1", Kind: KindTask}); !errors.Is(err, ErrClosed) {
		t.Fatalf("want ErrClosed, got %v", err)
	}
	if _, err := b.Register("late", RoleWorker); !errors.Is(err, ErrClosed) {
		t.Fatalf("want ErrClosed on late register, got %v", err)
	}
}

func TestForbiddenRoutesAndVerdictTaint(t *testing.T) {
	log := &memLog{}
	b := newBroker(t, Config{Log: log})
	for name, role := range map[string]Role{"orch": RoleOrchestrator, "w1": RoleWorker, "judge": RoleJudge, "lib": RoleLibrary} {
		if _, err := b.Register(name, role); err != nil {
			t.Fatal(err)
		}
	}
	cancel, done := run(t, b)
	defer stop(t, cancel, done)
	ctx := context.Background()
	cases := []Envelope{
		{From: "w1", To: "judge", Kind: KindPatch},   // workers only talk to the orchestrator
		{From: "orch", To: "w1", Kind: KindVerdict},  // verdict to worker
		{From: "judge", To: "w1", Kind: KindVerdict}, // judge cannot bypass the orchestrator
		{From: "orch", To: "lib", Kind: KindVerdict}, // verdict to library
		{From: "orch", To: "ghost", Kind: KindTask},  // unknown agent
	}
	for i, env := range cases {
		err := b.Send(ctx, env)
		if !errors.Is(err, ErrForbiddenRoute) && !errors.Is(err, ErrUnknownAgent) {
			t.Errorf("case %d: want rejection, got %v", i, err)
		}
	}
	if len(log.envs) != 0 {
		t.Fatalf("rejected envelopes logged: %+v", log.envs)
	}
	if err := b.Send(ctx, Envelope{From: "judge", To: "orch", Kind: KindVerdict}); err != nil {
		t.Fatalf("judge -> orchestrator verdict must be allowed: %v", err)
	}
	// Even a hand-written table cannot open a verdict route to a tainted role.
	bad := RouteTable{RoleOrchestrator: {RoleRefiner: {KindVerdict}}}
	if _, err := New(Config{SessionID: "s", Log: log, Routes: bad}); !errors.Is(err, ErrForbiddenRoute) {
		t.Fatalf("want ErrForbiddenRoute, got %v", err)
	}
}

func TestSendValidationAndLogFailure(t *testing.T) {
	log := &memLog{}
	b := newBroker(t, Config{Log: log})
	_, _ = b.Register("orch", RoleOrchestrator)
	_, _ = b.Register("w1", RoleWorker)
	cancel, done := run(t, b)
	defer stop(t, cancel, done)
	ctx := context.Background()
	big := json.RawMessage(`"` + string(bytes.Repeat([]byte("x"), MaxBodyBytes)) + `"`)
	for i, env := range []Envelope{
		{From: "orch", To: "w1", Kind: KindTask, Body: big},
		{From: "orch", To: "w1", Kind: KindTask, Body: json.RawMessage(`{bad`)},
		{From: "orch", To: "w1", Kind: KindTask, Ref: string(bytes.Repeat([]byte("r"), 300))},
	} {
		if err := b.Send(ctx, env); !errors.Is(err, ErrInvalid) {
			t.Errorf("case %d: want ErrInvalid, got %v", i, err)
		}
	}
	log.fail = errors.New("disk full")
	if err := b.Send(ctx, Envelope{From: "orch", To: "w1", Kind: KindTask}); err == nil {
		t.Fatal("log failure must fail the send")
	}
	log.fail = nil
	if err := b.Send(ctx, Envelope{From: "orch", To: "w1", Kind: KindTask}); err != nil {
		t.Fatal(err)
	}
	if log.envs[0].Seq != 1 {
		t.Fatalf("sequence must stay gap-free after log failure: %d", log.envs[0].Seq)
	}
	if _, err := b.Register("w1", RoleWorker); !errors.Is(err, ErrInvalid) {
		t.Fatal("duplicate register must fail")
	}
	if _, err := b.Register("Bad Name", RoleWorker); !errors.Is(err, ErrInvalid) {
		t.Fatal("bad name must fail")
	}
	if err := b.Run(ctx); !errors.Is(err, ErrInvalid) {
		t.Fatal("second Run must fail")
	}
}

func TestNewValidation(t *testing.T) {
	for i, cfg := range []Config{
		{SessionID: "", Log: &memLog{}},
		{SessionID: "s", Log: nil},
		{SessionID: "s", Log: &memLog{}, QueueSize: -1},
		{SessionID: "s", Log: &memLog{}, QueueSize: MaxQueueSize + 1},
		{SessionID: "s", Log: &memLog{}, Routes: RouteTable{RoleWorker: {RoleOrchestrator: {"bogus"}}}},
	} {
		if _, err := New(cfg); err == nil {
			t.Errorf("case %d accepted", i)
		}
	}
}

func TestConcurrentSendersRace(t *testing.T) {
	log := &memLog{}
	b := newBroker(t, Config{Log: log, QueueSize: MaxQueueSize})
	_, _ = b.Register("orch", RoleOrchestrator)
	inbox, _ := b.Register("w1", RoleWorker)
	cancel, done := run(t, b)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 50 {
				if err := b.Send(context.Background(), Envelope{From: "orch", To: "w1", Kind: KindTask}); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	wg.Wait()
	stop(t, cancel, done)
	var last int64
	n := 0
	for env := range inbox {
		if env.Seq <= last {
			t.Fatalf("sequence not monotonic: %d after %d", env.Seq, last)
		}
		last = env.Seq
		n++
	}
	if n != 400 || len(log.envs) != 400 {
		t.Fatalf("delivered %d logged %d", n, len(log.envs))
	}
}

func TestATIFAndStoreLogsWithIdempotentIngest(t *testing.T) {
	dir := t.TempDir()
	j, err := atif.OpenJournal(filepath.Join(dir, "sess.atif-e.jsonl"), atif.JournalOptions{})
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	b := newBroker(t, Config{Log: MultiLog{&ATIFLog{Journal: j}, StoreLog{Store: st}}})
	_, _ = b.Register("orch", RoleOrchestrator)
	_, _ = b.Register("w1", RoleWorker)
	cancel, done := run(t, b)
	ctx := context.Background()
	for _, env := range []Envelope{
		{From: "orch", To: "w1", Kind: KindTask, Ref: "ev-9", Body: json.RawMessage(`{"id":"S2-1"}`)},
		{From: "w1", To: "orch", Kind: KindPatch},
		{From: "orch", To: "w1", Kind: KindControl},
	} {
		if err := b.Send(ctx, env); err != nil {
			t.Fatal(err)
		}
	}
	stop(t, cancel, done)
	_ = j.Close()

	data, err := os.ReadFile(filepath.Join(dir, "sess.atif-e.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	doc, err := atif.ReadDocument(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	// The journal consolidates into one trajectory per sender.
	_, recs, err := atif.Consolidate(doc, atif.ConsolidateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	trajs := 0
	for _, r := range recs {
		if r.Type == atif.TypeTrajectory {
			trajs++
		}
	}
	if trajs != 2 {
		t.Fatalf("want 2 trajectories (orch, w1), got %d", trajs)
	}
	// Re-ingesting into the store that already holds them inserts nothing;
	// a fresh store receives all three.
	if n, err := IngestJournal(ctx, doc, st); err != nil || n != 0 {
		t.Fatalf("re-ingest: n=%d err=%v", n, err)
	}
	fresh, err := store.Open(filepath.Join(dir, "fresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fresh.Close() }()
	if n, err := IngestJournal(ctx, doc, fresh); err != nil || n != 3 {
		t.Fatalf("fresh ingest: n=%d err=%v", n, err)
	}
	msgs, err := fresh.ListMessages(ctx, "sess-1", 0)
	if err != nil || len(msgs) != 3 || msgs[0].Ref != "ev-9" || msgs[0].Body != `{"id":"S2-1"}` || msgs[1].SenderRole != "worker" {
		t.Fatalf("ingested messages wrong: %+v %v", msgs, err)
	}
}

func TestIngestRejectsTaintedVerdict(t *testing.T) {
	ext, _ := json.Marshal(envelopeExt{Seq: 1, FromRole: RoleOrchestrator, ToRole: RoleWorker, Kind: KindVerdict})
	doc := &atif.Document{Meta: atif.DocumentMeta{SchemaVersion: atif.SchemaVersion, DocumentType: atif.DocEvents}, Records: []atif.Record{{
		Type: atif.TypeEvent, SessionID: "s", TrajectoryID: "orch",
		Event: &atif.Event{EventID: "e1", Timestamp: "2026-12-29T00:00:00Z", Action: &atif.Action{
			ActionID: "e1", Canonical: &atif.CanonicalAction{MessageSend: &atif.CanonicalMessageSend{
				Sender: &atif.MessageParticipant{Name: "orch"}, Recipients: []atif.MessageParticipant{{Name: "w1"}}}},
			Extensions: atif.Extensions{EnvelopeNamespace: ext}}},
	}}}
	st, err := store.Open(filepath.Join(t.TempDir(), "c.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	if _, err := IngestJournal(context.Background(), doc, st); !errors.Is(err, ErrForbiddenRoute) {
		t.Fatalf("want ErrForbiddenRoute, got %v", err)
	}
}

func TestIngestRejectsForgedRoles(t *testing.T) {
	mk := func(seq int64, from, to string, fr, tr Role, k Kind) atif.Record {
		ext, _ := json.Marshal(envelopeExt{Seq: seq, FromRole: fr, ToRole: tr, Kind: k})
		id := "e" + string(rune('0'+seq))
		return atif.Record{Type: atif.TypeEvent, SessionID: "s", TrajectoryID: from,
			Event: &atif.Event{EventID: id, Timestamp: "2026-12-29T00:00:00Z", Action: &atif.Action{
				ActionID: id, Canonical: &atif.CanonicalAction{MessageSend: &atif.CanonicalMessageSend{
					Sender: &atif.MessageParticipant{Name: from}, Recipients: []atif.MessageParticipant{{Name: to}}}},
				Extensions: atif.Extensions{EnvelopeNamespace: ext}}}}
	}
	cases := [][]atif.Record{
		// w1 first acts as a worker, then is relabelled orchestrator to receive a verdict.
		{mk(1, "w1", "orch", RoleWorker, RoleOrchestrator, KindPatch), mk(2, "judge", "w1", RoleJudge, RoleOrchestrator, KindVerdict)},
		// unknown kind
		{mk(1, "orch", "w1", RoleOrchestrator, RoleWorker, "exfiltrate")},
		// route not in the table
		{mk(1, "w1", "judge", RoleWorker, RoleJudge, KindPatch)},
	}
	for i, recs := range cases {
		st, err := store.Open(filepath.Join(t.TempDir(), "c.db"))
		if err != nil {
			t.Fatal(err)
		}
		doc := &atif.Document{Meta: atif.DocumentMeta{SchemaVersion: atif.SchemaVersion, DocumentType: atif.DocEvents}, Records: recs}
		if _, err := IngestJournal(context.Background(), doc, st); !errors.Is(err, ErrForbiddenRoute) {
			t.Errorf("case %d: want ErrForbiddenRoute, got %v", i, err)
		}
		_ = st.Close()
	}
}
