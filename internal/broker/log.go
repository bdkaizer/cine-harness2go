package broker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/atif"
	"github.com/bdkaizer/cine-harness2go/internal/core/store"
)

// EnvelopeNamespace is the ATIF extension namespace carrying routing metadata
// for envelopes journaled by [ATIFLog].
const EnvelopeNamespace = "com.bdkaizer.charness.envelope"

// MultiLog appends to every log in order and stops at the first error.
type MultiLog []Log

// Append implements [Log].
func (m MultiLog) Append(ctx context.Context, env Envelope) error {
	for _, l := range m {
		if err := l.Append(ctx, env); err != nil {
			return err
		}
	}
	return nil
}

// StoreLog persists envelopes to the SQLite `broker_messages` table.
type StoreLog struct{ Store *store.Store }

// Append implements [Log].
func (l StoreLog) Append(ctx context.Context, env Envelope) error {
	_, err := l.Store.InsertMessage(ctx, toRecord(env))
	return err
}

func toRecord(env Envelope) store.MessageRecord {
	return store.MessageRecord{
		EnvelopeID: env.ID, SessionID: env.SessionID, Seq: env.Seq,
		SentAt: env.SentAt.UTC().Format(time.RFC3339Nano),
		Sender: env.From, SenderRole: string(env.FromRole),
		Recipient: env.To, RecipientRole: string(env.ToRole),
		Kind: string(env.Kind), Ref: env.Ref, Body: string(env.Body),
	}
}

// envelopeExt is the extension payload stored with each journaled envelope.
type envelopeExt struct {
	Seq      int64           `json:"seq"`
	FromRole Role            `json:"from_role"`
	ToRole   Role            `json:"to_role"`
	Kind     Kind            `json:"kind"`
	Ref      string          `json:"ref,omitempty"`
	Body     json.RawMessage `json:"body,omitempty"`
}

// ATIFLog journals each envelope as an ATIF `message_send` action in the
// sender's trajectory (trajectory_id = sender name, event_id = envelope ID).
// The first envelope from a sender also emits a `{ trajectory }` patch naming
// the agent. Safe for concurrent use.
type ATIFLog struct {
	Journal *atif.Journal

	mu    sync.Mutex
	known map[string]bool
}

// Append implements [Log].
func (l *ATIFLog) Append(_ context.Context, env Envelope) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.known == nil {
		l.known = map[string]bool{}
	}
	ts := env.SentAt.UTC().Format(time.RFC3339Nano)
	if !l.known[env.From] {
		err := l.Journal.AppendEvent(atif.Record{SessionID: env.SessionID, TrajectoryID: env.From, Event: &atif.Event{
			EventID: env.ID + "#agent", Timestamp: ts,
			Trajectory: &atif.Trajectory{Agent: &atif.AgentMetadata{Name: env.From, Role: string(env.FromRole)}},
		}})
		if err != nil && !errors.Is(err, atif.ErrDuplicateEvent) {
			return fmt.Errorf("broker: journal agent header: %w", err)
		}
		l.known[env.From] = true
	}
	ext, err := json.Marshal(envelopeExt{Seq: env.Seq, FromRole: env.FromRole, ToRole: env.ToRole, Kind: env.Kind, Ref: env.Ref, Body: env.Body})
	if err != nil {
		return fmt.Errorf("broker: marshal envelope extension: %w", err)
	}
	action := &atif.Action{
		ActionID: env.ID, Type: "tool", Name: "broker.send", EndTime: ts,
		Canonical: &atif.CanonicalAction{MessageSend: &atif.CanonicalMessageSend{
			Sender:     &atif.MessageParticipant{Name: env.From},
			Recipients: []atif.MessageParticipant{{Name: env.To, TrajectoryID: env.To}},
			ChannelID:  env.SessionID, MessageID: env.ID, Message: string(env.Kind),
		}},
		Extensions: atif.Extensions{EnvelopeNamespace: ext},
	}
	if err := l.Journal.AppendEvent(atif.Record{SessionID: env.SessionID, TrajectoryID: env.From,
		Event: &atif.Event{EventID: env.ID, Timestamp: ts, Action: action}}); err != nil {
		return fmt.Errorf("broker: journal envelope: %w", err)
	}
	return nil
}

// MessageInserter is the subset of *store.Store used by [IngestJournal].
type MessageInserter interface {
	InsertMessage(ctx context.Context, m store.MessageRecord) (bool, error)
}

// IngestJournal replays envelopes journaled by [ATIFLog] (for example from a
// remote node's mailbox) into s. It is idempotent: envelopes already present
// are skipped. It returns the number of newly inserted envelopes.
func IngestJournal(ctx context.Context, doc *atif.Document, s MessageInserter) (int, error) {
	if doc == nil || doc.Meta.DocumentType != atif.DocEvents {
		return 0, fmt.Errorf("%w: ingest requires an ATIF events document", ErrInvalid)
	}
	inserted := 0
	roles := map[string]Role{}
	for _, rec := range doc.Records {
		ev := rec.Event
		if rec.Type != atif.TypeEvent || ev == nil || ev.Action == nil || ev.Action.Canonical == nil || ev.Action.Canonical.MessageSend == nil {
			continue
		}
		raw, ok := ev.Action.Extensions[EnvelopeNamespace]
		if !ok {
			continue
		}
		var ext envelopeExt
		if err := json.Unmarshal(raw, &ext); err != nil {
			return inserted, fmt.Errorf("%w: event %s: %v", ErrInvalid, ev.EventID, err)
		}
		ms := ev.Action.Canonical.MessageSend
		if ms.Sender == nil || len(ms.Recipients) != 1 || rec.SessionID == "" {
			return inserted, fmt.Errorf("%w: event %s: malformed message_send", ErrInvalid, ev.EventID)
		}
		if len(ext.Body) > MaxBodyBytes {
			return inserted, fmt.Errorf("%w: event %s: body exceeds %d bytes", ErrInvalid, ev.EventID, MaxBodyBytes)
		}
		// Remote journals are untrusted: the declared roles must form an allowed
		// route, and the recipient's role must match the role it declared when
		// it first sent from this journal (if it did).
		if !slices.Contains(allKinds, ext.Kind) || !DefaultRoutes().allows(ext.FromRole, ext.ToRole, ext.Kind) {
			return inserted, fmt.Errorf("%w: event %s: %s(%s) -> %s(%s) kind %s", ErrForbiddenRoute, ev.EventID,
				ms.Sender.Name, ext.FromRole, ms.Recipients[0].Name, ext.ToRole, ext.Kind)
		}
		if r, ok := roles[ms.Sender.Name]; ok && r != ext.FromRole {
			return inserted, fmt.Errorf("%w: event %s: %s changed role %s -> %s", ErrForbiddenRoute, ev.EventID, ms.Sender.Name, r, ext.FromRole)
		}
		roles[ms.Sender.Name] = ext.FromRole
		if r, ok := roles[ms.Recipients[0].Name]; ok && r != ext.ToRole {
			return inserted, fmt.Errorf("%w: event %s: %s declared as %s but acts as %s", ErrForbiddenRoute, ev.EventID, ms.Recipients[0].Name, ext.ToRole, r)
		}
		roles[ms.Recipients[0].Name] = ext.ToRole
		ok2, err := s.InsertMessage(ctx, store.MessageRecord{
			EnvelopeID: ev.EventID, SessionID: rec.SessionID, Seq: ext.Seq, SentAt: ev.Timestamp,
			Sender: ms.Sender.Name, SenderRole: string(ext.FromRole),
			Recipient: ms.Recipients[0].Name, RecipientRole: string(ext.ToRole),
			Kind: string(ext.Kind), Ref: ext.Ref, Body: string(ext.Body),
		})
		if err != nil {
			return inserted, err
		}
		if ok2 {
			inserted++
		}
	}
	return inserted, nil
}
