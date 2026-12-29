package atif

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"regexp"
	"sync"
	"syscall"
	"time"
	"unicode"
)

// Limits applied when reading or writing documents.
const (
	MaxLineBytes     = 1 << 20
	MaxDocumentLines = 1 << 20
)

// Sentinel errors; inspect with errors.Is.
var (
	ErrUnsupportedVersion = errors.New("atif: unsupported schema_version")
	ErrInvalidRecord      = errors.New("atif: invalid record")
	ErrDuplicateEvent     = errors.New("atif: duplicate event_id")
	ErrBranchUnsupported  = errors.New("atif: branch events are not supported")
	ErrLineTooLong        = errors.New("atif: line exceeds limit")
	ErrJournalBusy        = errors.New("atif: journal locked by another writer")
)

// MaxJournalBytes caps a journal read by [OpenJournal] or [ReadDocumentFile].
const MaxJournalBytes = int64(MaxLineBytes) * 64

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:#@/+-]{0,255}$`)

// ValidID reports whether s is an acceptable session, trajectory, event, or
// action identifier for documents written by this package.
func ValidID(s string) bool { return idRe.MatchString(s) }

func validTimestamp(s string) bool {
	_, err := time.Parse(time.RFC3339Nano, s)
	return err == nil
}

func validNamespace(ns string) bool {
	if ns == "" || len(ns) > 256 {
		return false
	}
	for _, r := range ns {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// Document is a parsed NDJSON document.
type Document struct {
	Meta    DocumentMeta
	Records []Record // body records in file order (meta lines excluded)
}

// ReadDocument parses an NDJSON document from r, applying the RFC's
// crash-tolerant reader rules: an unterminated, unparseable final line is
// ignored; repeated compatible meta lines are tolerated; unknown row types
// are skipped. A headerless stream starting with an event row is accepted as
// an events document. Any other malformed line is an error.
func ReadDocument(r io.Reader) (*Document, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	doc := &Document{}
	haveMeta := false
	for lineNo := 1; ; lineNo++ {
		if lineNo > MaxDocumentLines {
			return nil, fmt.Errorf("%w: more than %d lines", ErrInvalidRecord, MaxDocumentLines)
		}
		line, terminated, err := readLine(br)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("atif: read line %d: %w", lineNo, err)
		}
		if len(bytes.TrimSpace(line)) > 0 {
			var rec Record
			if uErr := json.Unmarshal(line, &rec); uErr != nil {
				if !terminated {
					break // torn final line from a crashed writer
				}
				return nil, fmt.Errorf("%w: line %d: %v", ErrInvalidRecord, lineNo, uErr)
			}
			switch rec.Type {
			case TypeMeta:
				if rec.Meta == nil {
					return nil, fmt.Errorf("%w: line %d: meta row without meta", ErrInvalidRecord, lineNo)
				}
				if rec.Meta.SchemaVersion != SchemaVersion {
					return nil, fmt.Errorf("%w: %q", ErrUnsupportedVersion, rec.Meta.SchemaVersion)
				}
				if haveMeta && rec.Meta.DocumentType != doc.Meta.DocumentType {
					return nil, fmt.Errorf("%w: line %d: conflicting document_type", ErrInvalidRecord, lineNo)
				}
				if !haveMeta {
					if len(doc.Records) > 0 {
						return nil, fmt.Errorf("%w: line %d: meta after body rows", ErrInvalidRecord, lineNo)
					}
					doc.Meta, haveMeta = *rec.Meta, true
				}
			case TypeEvent, TypeSession, TypeTrajectory, TypeStep, TypeExtension:
				if !haveMeta {
					if rec.Type != TypeEvent {
						return nil, fmt.Errorf("%w: line %d: missing meta header", ErrInvalidRecord, lineNo)
					}
					doc.Meta = DocumentMeta{SchemaVersion: SchemaVersion, DocumentType: DocEvents}
					haveMeta = true
				}
				doc.Records = append(doc.Records, rec)
			default:
				// Unknown row types are skipped per the RFC.
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if !haveMeta {
		return nil, fmt.Errorf("%w: empty document", ErrInvalidRecord)
	}
	return doc, nil
}

// readLine returns one line without its terminator and whether it was
// newline-terminated. Lines over MaxLineBytes yield ErrLineTooLong.
func readLine(br *bufio.Reader) (line []byte, terminated bool, err error) {
	for {
		chunk, rErr := br.ReadSlice('\n')
		if len(line)+len(chunk) > MaxLineBytes+1 {
			return nil, false, ErrLineTooLong
		}
		line = append(line, chunk...)
		if errors.Is(rErr, bufio.ErrBufferFull) {
			continue
		}
		if n := len(line); n > 0 && line[n-1] == '\n' {
			return line[:n-1], true, rErr
		}
		return line, false, rErr
	}
}

// ValidateEvent checks an event record against the writer rules used by
// [Journal]: valid IDs and RFC 3339 timestamp, exactly one payload, no
// branch, trajectory_id present (session events need session_id instead),
// and well-formed step/action payloads.
func ValidateEvent(rec Record) error {
	if rec.Type != TypeEvent || rec.Event == nil {
		return fmt.Errorf("%w: not an event record", ErrInvalidRecord)
	}
	ev := rec.Event
	if !ValidID(ev.EventID) {
		return fmt.Errorf("%w: event_id %q", ErrInvalidRecord, ev.EventID)
	}
	if !validTimestamp(ev.Timestamp) {
		return fmt.Errorf("%w: event %s: timestamp %q is not RFC 3339", ErrInvalidRecord, ev.EventID, ev.Timestamp)
	}
	if len(ev.Branch) > 0 {
		return fmt.Errorf("%w: event %s", ErrBranchUnsupported, ev.EventID)
	}
	n := 0
	for _, set := range []bool{ev.Session != nil, ev.Trajectory != nil, ev.Step != nil, ev.Action != nil} {
		if set {
			n++
		}
	}
	if n != 1 {
		return fmt.Errorf("%w: event %s must carry exactly one payload", ErrInvalidRecord, ev.EventID)
	}
	if rec.SessionID != "" && !ValidID(rec.SessionID) {
		return fmt.Errorf("%w: session_id %q", ErrInvalidRecord, rec.SessionID)
	}
	if ev.Session != nil {
		if rec.SessionID == "" || rec.TrajectoryID != "" {
			return fmt.Errorf("%w: session event %s needs session_id and no trajectory_id", ErrInvalidRecord, ev.EventID)
		}
		return validateExtensions(ev.Session.Extensions)
	}
	if !ValidID(rec.TrajectoryID) {
		return fmt.Errorf("%w: trajectory_id %q", ErrInvalidRecord, rec.TrajectoryID)
	}
	if err := validateExtensions(ev.Extensions); err != nil {
		return err
	}
	switch {
	case ev.Step != nil:
		switch ev.Step.Source {
		case SourceAgent, SourceUser, SourceSystem:
		default:
			return fmt.Errorf("%w: event %s: step source %q", ErrInvalidRecord, ev.EventID, ev.Step.Source)
		}
		if ev.Step.StepID != nil {
			return fmt.Errorf("%w: event %s: step_id is derived and must be omitted", ErrInvalidRecord, ev.EventID)
		}
		for _, a := range ev.Step.Actions {
			if a == nil || !ValidID(a.ActionID) {
				return fmt.Errorf("%w: event %s: invalid action_id", ErrInvalidRecord, ev.EventID)
			}
			if err := validateMetrics(a.Metrics); err != nil {
				return err
			}
		}
		if err := validateMetrics(ev.Step.Metrics); err != nil {
			return err
		}
		return validateContent(ev.Step.Content, true)
	case ev.Action != nil:
		if !ValidID(ev.Action.ActionID) {
			return fmt.Errorf("%w: event %s: invalid action_id", ErrInvalidRecord, ev.EventID)
		}
		if err := validateMetrics(ev.Action.Metrics); err != nil {
			return err
		}
		return validateContent(ev.Action.Output, false)
	case ev.Trajectory != nil:
		return validateExtensions(ev.Trajectory.Extensions)
	}
	return nil
}

// maxCostUSD bounds per-step cost so rollups cannot overflow.
const maxCostUSD = 1e9

func validateMetrics(m *StepMetrics) error {
	if m == nil {
		return nil
	}
	for _, v := range []*int64{m.InputTokens, m.OutputTokens, m.CacheReadTokens, m.CacheWriteTokens, m.ReasoningTokens, m.RetryCount} {
		if v != nil && (*v < 0 || *v > 1<<40) {
			return fmt.Errorf("%w: token/retry count out of range", ErrInvalidRecord)
		}
	}
	for _, v := range []*float64{m.CostUSD, m.DurationMS} {
		if v != nil && (math.IsNaN(*v) || math.IsInf(*v, 0) || *v < 0 || *v > maxCostUSD*1e3) {
			return fmt.Errorf("%w: cost/duration must be finite and non-negative", ErrInvalidRecord)
		}
	}
	if m.CostUSD != nil && *m.CostUSD > maxCostUSD {
		return fmt.Errorf("%w: cost_usd exceeds %g", ErrInvalidRecord, float64(maxCostUSD))
	}
	return nil
}

func validateContent(parts []ContentPart, allowAction bool) error {
	for i, p := range parts {
		n := 0
		for _, set := range []bool{p.Text != nil, p.Reasoning != nil, len(p.Data) > 0, p.ActionID != ""} {
			if set {
				n++
			}
		}
		if n != 1 {
			return fmt.Errorf("%w: content part %d must carry exactly one payload", ErrInvalidRecord, i)
		}
		if p.ActionID != "" && !allowAction {
			return fmt.Errorf("%w: action parts are not allowed in action output", ErrInvalidRecord)
		}
		if err := validateExtensions(p.Extensions); err != nil {
			return err
		}
	}
	return nil
}

func validateExtensions(ext Extensions) error {
	for ns, raw := range ext {
		if !validNamespace(ns) {
			return fmt.Errorf("%w: extension namespace %q", ErrInvalidRecord, ns)
		}
		if t := bytes.TrimSpace(raw); len(t) == 0 || t[0] != '{' {
			return fmt.Errorf("%w: extension %q must be a JSON object", ErrInvalidRecord, ns)
		}
	}
	return nil
}

// Journal appends records to an "events" document on disk. It is safe for
// concurrent use; each Append call writes one complete line under a mutex.
type Journal struct {
	mu     sync.Mutex
	f      *os.File
	seen   map[string]struct{}
	closed bool
	sync   bool
}

// JournalOptions configures [OpenJournal].
type JournalOptions struct {
	// CreateTime is written into the meta header of a new journal.
	CreateTime string
	// Sync fsyncs after every append (durable but slower).
	Sync bool
}

func eventKey(rec Record) string {
	scope := rec.TrajectoryID
	if rec.Event.Session != nil {
		scope = "session:" + rec.SessionID
	}
	return scope + "\x00" + rec.Event.EventID
}

// OpenJournal opens or creates the events document at path (mode 0600). A
// new or empty file receives a meta header. An existing file is validated as
// an ATIF-v2.0 events document, its event IDs are loaded for duplicate
// detection, and a torn final line left by a crash is truncated away before
// appending.
func OpenJournal(path string, opts JournalOptions) (*Journal, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("atif: open journal: %w", err)
	}
	// One writer per journal across processes: the exclusive advisory lock is
	// held for the Journal's lifetime, so torn-tail truncation and appends can
	// never interleave with another process.
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: %s: %v", ErrJournalBusy, path, err)
	}
	j := &Journal{f: f, seen: map[string]struct{}{}, sync: opts.Sync}
	if err := j.init(opts); err != nil {
		_ = f.Close()
		return nil, err
	}
	return j, nil
}

func (j *Journal) init(opts JournalOptions) error {
	st, err := j.f.Stat()
	if err != nil {
		return fmt.Errorf("atif: stat journal: %w", err)
	}
	if st.Size() == 0 {
		if opts.CreateTime != "" && !validTimestamp(opts.CreateTime) {
			return fmt.Errorf("%w: create_time %q", ErrInvalidRecord, opts.CreateTime)
		}
		meta := Record{Type: TypeMeta, Meta: &DocumentMeta{SchemaVersion: SchemaVersion, DocumentType: DocEvents, CreateTime: opts.CreateTime}}
		return j.writeLocked(meta)
	}
	data, err := io.ReadAll(io.LimitReader(j.f, MaxJournalBytes+1))
	if err != nil {
		return fmt.Errorf("atif: read journal: %w", err)
	}
	if int64(len(data)) != st.Size() {
		return fmt.Errorf("%w: journal larger than %d bytes", ErrInvalidRecord, MaxJournalBytes)
	}
	if last := bytes.LastIndexByte(data, '\n'); last != len(data)-1 {
		// Drop the torn tail so the next append starts on a fresh line.
		if err := j.f.Truncate(int64(last + 1)); err != nil {
			return fmt.Errorf("atif: truncate torn journal tail: %w", err)
		}
		data = data[:last+1]
	}
	doc, err := ReadDocument(bytes.NewReader(data))
	if err != nil {
		return err
	}
	if doc.Meta.DocumentType != DocEvents {
		return fmt.Errorf("%w: journal document_type %q", ErrInvalidRecord, doc.Meta.DocumentType)
	}
	for _, rec := range doc.Records {
		if rec.Type == TypeEvent && rec.Event != nil {
			j.seen[eventKey(rec)] = struct{}{}
		}
	}
	return nil // O_APPEND positions every write at end of file
}

// ReadDocumentFile reads the document at path, rejecting files larger than
// [MaxJournalBytes].
func ReadDocumentFile(path string) (*Document, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("atif: open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, MaxJournalBytes+1))
	if err != nil {
		return nil, fmt.Errorf("atif: read %s: %w", path, err)
	}
	if int64(len(data)) > MaxJournalBytes {
		return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrInvalidRecord, path, MaxJournalBytes)
	}
	return ReadDocument(bytes.NewReader(data))
}

// AppendEvent validates rec with [ValidateEvent], rejects duplicate event IDs
// within the same trajectory (or session), and appends it.
func (j *Journal) AppendEvent(rec Record) error {
	rec.Type = TypeEvent
	if err := ValidateEvent(rec); err != nil {
		return err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return errors.New("atif: journal closed")
	}
	key := eventKey(rec)
	if _, dup := j.seen[key]; dup {
		return fmt.Errorf("%w: %s", ErrDuplicateEvent, rec.Event.EventID)
	}
	if err := j.writeLocked(rec); err != nil {
		return err
	}
	j.seen[key] = struct{}{}
	return nil
}

// AppendExtension appends an extension row.
func (j *Journal) AppendExtension(sessionID, trajectoryID string, ext ExtensionPayload) error {
	if !validNamespace(ext.Namespace) {
		return fmt.Errorf("%w: extension namespace %q", ErrInvalidRecord, ext.Namespace)
	}
	if t := bytes.TrimSpace(ext.Data); len(t) == 0 || t[0] != '{' {
		return fmt.Errorf("%w: extension data must be a JSON object", ErrInvalidRecord)
	}
	if (sessionID != "" && !ValidID(sessionID)) || (trajectoryID != "" && !ValidID(trajectoryID)) {
		return fmt.Errorf("%w: invalid extension routing ids", ErrInvalidRecord)
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return errors.New("atif: journal closed")
	}
	return j.writeLocked(Record{Type: TypeExtension, SessionID: sessionID, TrajectoryID: trajectoryID, Extension: &ext})
}

func (j *Journal) writeLocked(rec Record) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("atif: marshal record: %w", err)
	}
	if len(raw) > MaxLineBytes {
		return fmt.Errorf("%w: %d bytes", ErrLineTooLong, len(raw))
	}
	if _, err := j.f.Write(append(raw, '\n')); err != nil {
		return fmt.Errorf("atif: write journal: %w", err)
	}
	if j.sync {
		if err := j.f.Sync(); err != nil {
			return fmt.Errorf("atif: sync journal: %w", err)
		}
	}
	return nil
}

// Close flushes and closes the journal. It is idempotent.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return nil
	}
	j.closed = true
	if err := j.f.Close(); err != nil {
		return fmt.Errorf("atif: close journal: %w", err)
	}
	return nil
}

// WriteDocument writes meta followed by recs as NDJSON to w.
func WriteDocument(w io.Writer, meta DocumentMeta, recs []Record) error {
	bw := bufio.NewWriter(w)
	enc := func(rec Record) error {
		raw, err := json.Marshal(rec)
		if err != nil {
			return fmt.Errorf("atif: marshal record: %w", err)
		}
		if _, err := bw.Write(append(raw, '\n')); err != nil {
			return fmt.Errorf("atif: write document: %w", err)
		}
		return nil
	}
	if err := enc(Record{Type: TypeMeta, Meta: &meta}); err != nil {
		return err
	}
	for _, r := range recs {
		if err := enc(r); err != nil {
			return err
		}
	}
	if err := bw.Flush(); err != nil {
		return fmt.Errorf("atif: flush document: %w", err)
	}
	return nil
}
