package mcpcine

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// Default TTLs for SEP-2567 state handles and Dual-Tier MRTR gates.
const (
	DefaultPreviewTokenTTL = 10 * time.Minute
	DefaultApprovalTTL     = 15 * time.Minute
	DefaultCIReceiptTTL    = 6 * time.Hour
)

// Sentinel approval & state-handle errors.
var (
	ErrApprovalNotFound = errors.New("mcpcine: approval request not found")
	ErrApprovalPending  = errors.New("mcpcine: approval request has not been granted by a human operator yet")
	ErrApprovalRejected = errors.New("mcpcine: approval request was rejected by operator")
	ErrApprovalExpired  = errors.New("mcpcine: approval or state token expired")
	ErrApprovalConsumed = errors.New("mcpcine: approval request was already consumed")
	ErrApprovalMismatch = errors.New("mcpcine: token or approval does not match tool arguments")
)

var approvalIDRe = regexp.MustCompile(`^apr-[a-f0-9]{12}$`)

// ApprovalRecord is persisted inside the private 0700 ApprovalVault directory
// (`<vaultDir>/approvals/<approval_id>.json`). The raw 6-char human code is
// NEVER stored in plaintext or returned over MCP; only its SHA-256 digest is
// stored, and the code is printed exclusively to the human terminal when
// `charness2go approve <id>` is executed out-of-band.
type ApprovalRecord struct {
	ApprovalID string         `json:"approval_id"`
	Tool       string         `json:"tool"`
	Repo       string         `json:"repo,omitempty"`
	Summary    string         `json:"summary"`
	ArgsSHA256 string         `json:"args_sha256"`
	Preview    map[string]any `json:"preview,omitempty"`
	CreatedAt  string         `json:"created_at"`
	ExpiresAt  string         `json:"expires_at"`
	Status     string         `json:"status"` // "pending" | "approved" | "rejected" | "consumed"
	CodeSHA256 string         `json:"code_sha256,omitempty"`
	DecidedAt  string         `json:"decided_at,omitempty"`
	ConsumedAt string         `json:"consumed_at,omitempty"`
}

// ApprovalVault manages the private 0700 state directory backing:
//  1. Tier 1 `preview_token` HMAC signing (`prv1.<exp>.<sig>`),
//  2. Tier 2 out-of-band human approvals (`apr-<hex>`), and
//  3. SEP-2567 durable `ci_receipt` state handles (`cir1.<exp>.<sig>` + disk cache).
type ApprovalVault struct {
	dir string
	now func() time.Time
}

// DefaultStateDir returns the private per-user `0700` state directory
// (`$CHARNESS_STATE_DIR` when set, else `$XDG_RUNTIME_DIR/charness2go-locks`,
// else `<UserCacheDir>/charness2go-locks`).
func DefaultStateDir() (string, error) {
	if explicit := strings.TrimSpace(os.Getenv("CHARNESS_STATE_DIR")); explicit != "" {
		return ensurePrivateDir(explicit)
	}
	base := strings.TrimSpace(os.Getenv("XDG_RUNTIME_DIR"))
	if base == "" {
		c, err := os.UserCacheDir()
		if err != nil {
			base = os.TempDir()
		} else {
			base = c
		}
	}
	return ensurePrivateDir(filepath.Join(base, "charness2go-locks"))
}

func ensurePrivateDir(dir string) (string, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", fmt.Errorf("mcpcine: create state dir %s: %w", abs, err)
	}
	st, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", fmt.Errorf("mcpcine: state dir %s must be a real directory", abs)
	}
	if st.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(abs, 0o700); err != nil {
			return "", fmt.Errorf("mcpcine: tighten state dir %s permissions: %w", abs, err)
		}
	}
	return abs, nil
}

// OpenApprovalVault opens or initializes an [ApprovalVault] rooted at dir (when
// empty, [DefaultStateDir] is used).
func OpenApprovalVault(dir string, now func() time.Time) (*ApprovalVault, error) {
	var resolved string
	var err error
	if strings.TrimSpace(dir) == "" {
		resolved, err = DefaultStateDir()
	} else {
		resolved, err = ensurePrivateDir(dir)
	}
	if err != nil {
		return nil, err
	}
	if _, err := ensurePrivateDir(filepath.Join(resolved, "approvals")); err != nil {
		return nil, err
	}
	if now == nil {
		now = time.Now
	}
	v := &ApprovalVault{dir: resolved, now: now}
	if _, err := v.loadOrCreateKey(); err != nil {
		return nil, err
	}
	return v, nil
}

// Dir returns the vault's absolute directory path.
func (v *ApprovalVault) Dir() string { return v.dir }

func (v *ApprovalVault) keyPath() string      { return filepath.Join(v.dir, "state.key") }
func (v *ApprovalVault) lockPath() string     { return filepath.Join(v.dir, "vault.lock") }
func (v *ApprovalVault) receiptsPath() string { return filepath.Join(v.dir, "ci-receipts.json") }
func (v *ApprovalVault) recordPath(id string) string {
	return filepath.Join(v.dir, "approvals", id+".json")
}

func (v *ApprovalVault) loadOrCreateKey() ([]byte, error) {
	var key []byte
	err := fsx.WithFlock(context.Background(), v.lockPath(), func() error {
		if raw, rErr := os.ReadFile(v.keyPath()); rErr == nil {
			decoded, dErr := hex.DecodeString(strings.TrimSpace(string(raw)))
			if dErr == nil && len(decoded) == 32 {
				key = decoded
				return nil
			}
		}
		buf := make([]byte, 32)
		if _, rErr := rand.Read(buf); rErr != nil {
			return fmt.Errorf("mcpcine: generate state key: %w", rErr)
		}
		if wErr := fsx.AtomicWrite(v.keyPath(), []byte(hex.EncodeToString(buf)+"\n"), 0o600); wErr != nil {
			return fmt.Errorf("mcpcine: write state key: %w", wErr)
		}
		key = buf
		return nil
	})
	return key, err
}

func (v *ApprovalVault) signHMAC(domain string, parts ...string) (string, error) {
	key, err := v.loadOrCreateKey()
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(domain))
	for _, p := range parts {
		_, _ = mac.Write([]byte{0})
		_, _ = mac.Write([]byte(p))
	}
	return hex.EncodeToString(mac.Sum(nil)), nil
}

// CanonicalArgsDigest computes a deterministic SHA-256 hex digest over toolName
// and canonical JSON-marshaled fields so parameter mutations invalidate both
// Tier 1 preview_tokens and Tier 2 human approvals.
func CanonicalArgsDigest(toolName string, canonicalFields any) string {
	raw, _ := json.Marshal(canonicalFields)
	sum := sha256.Sum256(append([]byte(toolName+"\x00"), raw...))
	return hex.EncodeToString(sum[:])
}

// --- Tier 1: Agent Self-Check `preview_token` (Stateless 2-Phase Commit) ---

// MintPreviewToken mints a stateless HMAC-signed `prv1.<exp>.<sig>` token bound
// to toolName and argsDigest.
func (v *ApprovalVault) MintPreviewToken(toolName, argsDigest string, ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = DefaultPreviewTokenTTL
	}
	exp := v.now().UTC().Add(ttl)
	expStr := strconv.FormatInt(exp.Unix(), 10)
	sig, err := v.signHMAC("prv1", toolName, argsDigest, expStr)
	if err != nil {
		return "", time.Time{}, err
	}
	return "prv1." + expStr + "." + sig, exp, nil
}

// VerifyPreviewToken validates a `prv1.<exp>.<sig>` token against toolName,
// argsDigest, and the vault's clock.
func (v *ApprovalVault) VerifyPreviewToken(token, toolName, argsDigest string) error {
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 || parts[0] != "prv1" {
		return fmt.Errorf("%w: malformed preview_token", ErrApprovalMismatch)
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return fmt.Errorf("%w: invalid preview_token expiry", ErrApprovalMismatch)
	}
	if !v.now().UTC().Before(time.Unix(expUnix, 0)) {
		return ErrApprovalExpired
	}
	wantSig, err := v.signHMAC("prv1", toolName, argsDigest, parts[1])
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(parts[2]), []byte(wantSig)) != 1 {
		return fmt.Errorf("%w: preview_token does not match current tool arguments", ErrApprovalMismatch)
	}
	return nil
}

// --- SEP-2567: Explicit Restart-Durable `ci_receipt` State Handle ---

// MintCIReceipt mints an HMAC-signed `cir1.<exp>.<sig>` state handle bound to
// (repo, headSHA, treeHash) and persists it in `ci-receipts.json` so `patch.export`
// can verify green CI across `_mcp-cine` restarts.
func (v *ApprovalVault) MintCIReceipt(repo, headSHA, treeHash string, ttl time.Duration) (string, error) {
	if ttl <= 0 {
		ttl = DefaultCIReceiptTTL
	}
	exp := v.now().UTC().Add(ttl)
	expStr := strconv.FormatInt(exp.Unix(), 10)
	sig, err := v.signHMAC("cir1", repo, headSHA, treeHash, expStr)
	if err != nil {
		return "", err
	}
	tok := "cir1." + expStr + "." + sig
	_ = fsx.WithFlock(context.Background(), v.lockPath(), func() error {
		m := v.readReceiptsMapLocked()
		m[repo] = tok
		raw, mErr := json.MarshalIndent(m, "", "  ")
		if mErr != nil {
			return mErr
		}
		return fsx.AtomicWrite(v.receiptsPath(), append(raw, '\n'), 0o600)
	})
	return tok, nil
}

// VerifyCIReceipt checks an explicit `cir1.<exp>.<sig>` handle (or, when token
// is empty, the persisted disk receipt for repo) against the exact current
// (repo, headSHA, treeHash).
func (v *ApprovalVault) VerifyCIReceipt(token, repo, headSHA, treeHash string) (string, bool) {
	if repo == "" || headSHA == "" || treeHash == "" {
		return "", false
	}
	cand := strings.TrimSpace(token)
	if cand == "" {
		_ = fsx.WithFlock(context.Background(), v.lockPath(), func() error {
			cand = v.readReceiptsMapLocked()[repo]
			return nil
		})
	}
	parts := strings.Split(cand, ".")
	if len(parts) != 3 || parts[0] != "cir1" {
		return "", false
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || !v.now().UTC().Before(time.Unix(expUnix, 0)) {
		return "", false
	}
	wantSig, err := v.signHMAC("cir1", repo, headSHA, treeHash, parts[1])
	if err != nil {
		return "", false
	}
	if subtle.ConstantTimeCompare([]byte(parts[2]), []byte(wantSig)) != 1 {
		return "", false
	}
	return cand, true
}

func (v *ApprovalVault) readReceiptsMapLocked() map[string]string {
	out := map[string]string{}
	raw, err := os.ReadFile(v.receiptsPath())
	if err != nil {
		return out
	}
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		out = map[string]string{}
	}
	return out
}

// --- Tier 2: Out-of-Band Human Approval Gate ---

// Stage writes a new `pending` [ApprovalRecord] into the vault and returns it.
// No secret code is generated or returned here, so the calling MCP agent cannot
// self-approve.
func (v *ApprovalVault) Stage(toolName, repo, summary, argsDigest string, preview map[string]any, ttl time.Duration) (ApprovalRecord, error) {
	if ttl <= 0 {
		ttl = DefaultApprovalTTL
	}
	idBytes := make([]byte, 6)
	if _, err := rand.Read(idBytes); err != nil {
		return ApprovalRecord{}, err
	}
	now := v.now().UTC()
	rec := ApprovalRecord{
		ApprovalID: "apr-" + hex.EncodeToString(idBytes),
		Tool:       toolName,
		Repo:       repo,
		Summary:    summary,
		ArgsSHA256: argsDigest,
		Preview:    preview,
		CreatedAt:  now.Format(time.RFC3339Nano),
		ExpiresAt:  now.Add(ttl).Format(time.RFC3339Nano),
		Status:     "pending",
	}
	err := fsx.WithFlock(context.Background(), v.lockPath(), func() error {
		return v.writeRecordLocked(rec)
	})
	return rec, err
}

// List returns all non-expired (or all when includeAll is true) approval
// records sorted by creation time.
func (v *ApprovalVault) List(includeAll bool) ([]ApprovalRecord, error) {
	var out []ApprovalRecord
	now := v.now().UTC()
	err := fsx.WithFlock(context.Background(), v.lockPath(), func() error {
		entries, rErr := os.ReadDir(filepath.Join(v.dir, "approvals"))
		if rErr != nil {
			return rErr
		}
		for _, e := range entries {
			id, ok := strings.CutSuffix(e.Name(), ".json")
			if !ok || !approvalIDRe.MatchString(id) {
				continue
			}
			rec, lErr := v.readRecordLocked(id)
			if lErr != nil {
				continue
			}
			exp, pErr := time.Parse(time.RFC3339Nano, rec.ExpiresAt)
			if !includeAll && (pErr != nil || !now.Before(exp) || rec.Status != "pending") {
				continue
			}
			out = append(out, rec)
		}
		return nil
	})
	slices.SortFunc(out, func(a, b ApprovalRecord) int {
		return strings.Compare(a.CreatedAt, b.CreatedAt)
	})
	return out, err
}

// Approve grants an out-of-band human approval for approvalID, marking it
// `approved` in the vault and returning a fresh 6-character human confirmation
// code (whose SHA-256 is stored on the record) that the operator may optionally
// paste into chat.
func (v *ApprovalVault) Approve(approvalID string) (rec ApprovalRecord, humanCode string, err error) {
	id := strings.TrimSpace(approvalID)
	if !approvalIDRe.MatchString(id) {
		return ApprovalRecord{}, "", fmt.Errorf("%w: %q", ErrApprovalNotFound, approvalID)
	}
	codeBytes := make([]byte, 3)
	if _, rErr := rand.Read(codeBytes); rErr != nil {
		return ApprovalRecord{}, "", rErr
	}
	code := strings.ToUpper(hex.EncodeToString(codeBytes))
	codeSum := sha256.Sum256([]byte(code))

	err = fsx.WithFlock(context.Background(), v.lockPath(), func() error {
		cur, rErr := v.readRecordLocked(id)
		if rErr != nil {
			return rErr
		}
		if cur.Status == "consumed" {
			return ErrApprovalConsumed
		}
		if cur.Status == "rejected" {
			return ErrApprovalRejected
		}
		exp, pErr := time.Parse(time.RFC3339Nano, cur.ExpiresAt)
		if pErr != nil || !v.now().UTC().Before(exp) {
			return ErrApprovalExpired
		}
		cur.Status = "approved"
		cur.CodeSHA256 = hex.EncodeToString(codeSum[:])
		cur.DecidedAt = v.now().UTC().Format(time.RFC3339Nano)
		rec = cur
		humanCode = code
		return v.writeRecordLocked(cur)
	})
	return rec, humanCode, err
}

// Reject marks approvalID rejected out-of-band so it can never be consumed.
func (v *ApprovalVault) Reject(approvalID string) (ApprovalRecord, error) {
	id := strings.TrimSpace(approvalID)
	if !approvalIDRe.MatchString(id) {
		return ApprovalRecord{}, fmt.Errorf("%w: %q", ErrApprovalNotFound, approvalID)
	}
	var rec ApprovalRecord
	err := fsx.WithFlock(context.Background(), v.lockPath(), func() error {
		cur, rErr := v.readRecordLocked(id)
		if rErr != nil {
			return rErr
		}
		if cur.Status == "consumed" {
			return ErrApprovalConsumed
		}
		cur.Status = "rejected"
		cur.DecidedAt = v.now().UTC().Format(time.RFC3339Nano)
		rec = cur
		return v.writeRecordLocked(cur)
	})
	return rec, err
}

// VerifyAndConsume atomically verifies that approvalID was approved out-of-band,
// has not expired or been consumed, matches toolName + argsDigest (and optional
// humanCode when supplied), and marks it `consumed` so it cannot be replayed.
func (v *ApprovalVault) VerifyAndConsume(approvalID, humanCode, toolName, argsDigest string) error {
	id := strings.TrimSpace(approvalID)
	if !approvalIDRe.MatchString(id) {
		return fmt.Errorf("%w: %q", ErrApprovalNotFound, approvalID)
	}
	return fsx.WithFlock(context.Background(), v.lockPath(), func() error {
		cur, err := v.readRecordLocked(id)
		if err != nil {
			return err
		}
		switch cur.Status {
		case "consumed":
			return ErrApprovalConsumed
		case "rejected":
			return ErrApprovalRejected
		case "pending":
			return ErrApprovalPending
		case "approved":
		default:
			return ErrApprovalPending
		}
		exp, pErr := time.Parse(time.RFC3339Nano, cur.ExpiresAt)
		if pErr != nil || !v.now().UTC().Before(exp) {
			return ErrApprovalExpired
		}
		if cur.Tool != toolName || subtle.ConstantTimeCompare([]byte(cur.ArgsSHA256), []byte(argsDigest)) != 1 {
			return ErrApprovalMismatch
		}
		if trimmedCode := strings.ToUpper(strings.TrimSpace(humanCode)); trimmedCode != "" && cur.CodeSHA256 != "" {
			sum := sha256.Sum256([]byte(trimmedCode))
			gotHex := hex.EncodeToString(sum[:])
			if subtle.ConstantTimeCompare([]byte(gotHex), []byte(cur.CodeSHA256)) != 1 {
				return fmt.Errorf("%w: invalid approval_code", ErrApprovalMismatch)
			}
		}
		cur.Status = "consumed"
		cur.ConsumedAt = v.now().UTC().Format(time.RFC3339Nano)
		return v.writeRecordLocked(cur)
	})
}

func (v *ApprovalVault) readRecordLocked(id string) (ApprovalRecord, error) {
	p := v.recordPath(id)
	st, err := os.Lstat(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ApprovalRecord{}, fmt.Errorf("%w: %s", ErrApprovalNotFound, id)
		}
		return ApprovalRecord{}, err
	}
	if !st.Mode().IsRegular() {
		return ApprovalRecord{}, fmt.Errorf("mcpcine: approval file %s is not regular", p)
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return ApprovalRecord{}, err
	}
	var rec ApprovalRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return ApprovalRecord{}, err
	}
	return rec, nil
}

func (v *ApprovalVault) writeRecordLocked(rec ApprovalRecord) error {
	raw, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(v.recordPath(rec.ApprovalID), append(raw, '\n'), 0o600)
}
