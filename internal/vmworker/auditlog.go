package vmworker

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultHeartbeatInterval is the default proof-of-life heartbeat cadence
// emitted while `scripts/ci.sh` executes inside a Gemini Sandbox VM.
const DefaultHeartbeatInterval = 5 * time.Minute

// AuditKV is one ordered `key=value` field appended to a machine-readable
// single-line audit event.
type AuditKV struct {
	Key   string
	Value string
}

// AuditEvent describes one single-line, `egrep`-friendly RFC 3339 UTC lifecycle
// event emitted by `h2go-vm` (`START`, `AUDIT`, `HEARTBEAT`, `CI`, `EXPORT`,
// `FAIL`, `QUEUE_COMPLETE`).
type AuditEvent struct {
	Timestamp time.Time
	Host      string
	Stage     string
	Repo      string
	Branch    string
	Event     string
	Fields    []AuditKV
}

// FormatAuditLine formats ev as a single-line RFC 3339 UTC `key=value` record
// with any newlines, tabs, or whitespace safely escaped so downstream `grep`
// / `tail -f` consumers never see broken multiline records.
func FormatAuditLine(ev AuditEvent) string {
	ts := ev.Timestamp.UTC()
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	host := strings.TrimSpace(ev.Host)
	if host == "" {
		host = "gemvm"
	}
	var b strings.Builder
	b.WriteString(ts.Format(time.RFC3339))
	b.WriteString(" host=")
	b.WriteString(sanitizeAuditValue(host))
	if s := strings.TrimSpace(ev.Stage); s != "" {
		b.WriteString(" stage=")
		b.WriteString(sanitizeAuditValue(s))
	}
	if r := strings.TrimSpace(ev.Repo); r != "" {
		b.WriteString(" repo=")
		b.WriteString(sanitizeAuditValue(r))
	}
	if br := strings.TrimSpace(ev.Branch); br != "" {
		b.WriteString(" branch=")
		b.WriteString(sanitizeAuditValue(br))
	}
	if e := strings.TrimSpace(ev.Event); e != "" {
		b.WriteString(" event=")
		b.WriteString(sanitizeAuditValue(e))
	}
	for _, kv := range ev.Fields {
		k := strings.TrimSpace(kv.Key)
		if k == "" {
			continue
		}
		b.WriteByte(' ')
		b.WriteString(sanitizeAuditKey(k))
		b.WriteByte('=')
		b.WriteString(sanitizeAuditValue(kv.Value))
	}
	return b.String()
}

func sanitizeAuditKey(k string) string {
	var b strings.Builder
	for _, r := range k {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "k"
	}
	return b.String()
}

func sanitizeAuditValue(v string) string {
	cleaned := strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(v)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return `""`
	}
	needsQuote := false
	for _, r := range cleaned {
		if r <= 0x20 || r == '"' || r == '=' || r == '\\' || r == 0x7f {
			needsQuote = true
			break
		}
	}
	if needsQuote {
		return strconv.Quote(cleaned)
	}
	return cleaned
}

// StageAuditLogPath returns `<stateDir>/stages/<stage-id>.audit.log`.
func StageAuditLogPath(stateDir, stageID string) (string, error) {
	if !ValidStageID(stageID) {
		return "", fmt.Errorf("vmworker: invalid stage id %q", stageID)
	}
	return filepath.Join(stagesDir(stateDir), stageID+".audit.log"), nil
}

// BootEventsLogPath returns the VM-wide startup/boot event log sibling to
// stateDir (`<dirname(stateDir)>/boot.events.log`, e.g. `/tmp/h2go/boot.events.log`).
func BootEventsLogPath(stateDir string) string {
	dir := strings.TrimSpace(stateDir)
	if dir == "" {
		dir = DefaultStateDir
	}
	return filepath.Join(filepath.Dir(filepath.Clean(dir)), "boot.events.log")
}

// AppendBootEvent appends one single-line lifecycle event (such as `START_FAIL`)
// to the VM-wide startup log ([BootEventsLogPath]) so pre-export startup retries
// and boot failures are automatically captured in `<stem>.audit.log`.
func AppendBootEvent(stateDir string, ev AuditEvent) error {
	p := BootEventsLogPath(stateDir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("vmworker: create boot log dir: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("vmworker: open boot log %q: %w", p, err)
	}
	_, wErr := io.WriteString(f, FormatAuditLine(ev)+"\n")
	cErr := f.Close()
	if wErr != nil {
		return fmt.Errorf("vmworker: write boot log %q: %w", p, wErr)
	}
	return cErr
}

// ReadCappedBootEvents reads up to the trailing maxBytes of [BootEventsLogPath]
// (aligned to a line boundary when truncated), returning nil if absent or empty.
func ReadCappedBootEvents(stateDir string, maxBytes int) []byte {
	raw, err := os.ReadFile(BootEventsLogPath(stateDir))
	if err != nil || len(raw) == 0 {
		return nil
	}
	if maxBytes > 0 && len(raw) > maxBytes {
		tail := raw[len(raw)-maxBytes:]
		if nl := strings.IndexByte(string(tail), '\n'); nl >= 0 && nl+1 < len(tail) {
			tail = tail[nl+1:]
		}
		raw = tail
	}
	if raw[len(raw)-1] != '\n' {
		raw = append(raw, '\n')
	}
	return raw
}

// AppendAuditEvent writes one formatted single-line event to `out` (when non-nil)
// and appends it to `<stateDir>/stages/<stageID>.audit.log` (when `stageID` is valid).
func AppendAuditEvent(stateDir, stageID string, out io.Writer, ev AuditEvent) error {
	line := FormatAuditLine(ev) + "\n"
	if out != nil {
		_, _ = io.WriteString(out, line)
	}
	if strings.TrimSpace(stageID) == "" {
		return nil
	}
	p, err := StageAuditLogPath(stateDir, stageID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("vmworker: create audit log dir: %w", err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("vmworker: open audit log %q: %w", p, err)
	}
	_, wErr := io.WriteString(f, line)
	cErr := f.Close()
	if wErr != nil {
		return fmt.Errorf("vmworker: write audit log %q: %w", p, wErr)
	}
	return cErr
}

// StartHeartbeat starts a background ticker that calls emit(elapsedSec) every
// interval until ctx is cancelled or the returned stop function is called.
// The returned stop function is idempotent and waits for the goroutine to exit.
func StartHeartbeat(ctx context.Context, interval time.Duration, emit func(elapsedSec int)) func() {
	if interval <= 0 || emit == nil {
		return func() {}
	}
	hbCtx, cancel := context.WithCancel(ctx)
	start := time.Now()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-hbCtx.Done():
				return
			case now := <-ticker.C:
				elapsed := int(now.Sub(start).Seconds())
				if elapsed < 1 {
					elapsed = 1
				}
				emit(elapsed)
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			wg.Wait()
		})
	}
}
