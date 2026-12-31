package vmworker

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
	"github.com/bdkaizer/cine-harness2go/internal/v3drive"
)

// Default directory locations inside Gemini Sandbox VMs.
const (
	DefaultBundlesDir = "/tmp/cine-bundles"
	DefaultReposRoot  = "/tmp/cine-gemvm-repos"
	DefaultWorkRoot   = "/tmp/work"
	DefaultOutRoot    = "/tmp/gem-out"
	DefaultStateDir   = "/tmp/h2go/state"
)

// Stage lifecycle status values.
const (
	StageStatusActive   = "active"
	StageStatusExported = "exported"
	StageStatusFailed   = "failed"
)

// StageState records persistent bookkeeping for one isolated VM stage checkout
// outside the git working tree (`<stateDir>/stages/<stage-id>.json`).
type StageState struct {
	StageID       string   `json:"stage_id"`
	StageDir      string   `json:"stage_dir"`
	Repo          string   `json:"repo"`
	Branch        string   `json:"branch,omitempty"`
	BaseSHA       string   `json:"base_sha"`
	DispatchID    string   `json:"dispatch_id,omitempty"`
	PRTitle       string   `json:"pr_title,omitempty"`
	BriefPath     string   `json:"brief_path,omitempty"`
	Status        string   `json:"status"` // "active" | "exported" | "failed"
	StartedAtUTC  string   `json:"started_at_utc"`
	UpdatedAtUTC  string   `json:"updated_at_utc"`
	ExportedFiles []string `json:"exported_files,omitempty"`
	LastError     string   `json:"last_error,omitempty"`
}

// GenerateStageID creates a collision-free stage identifier for Case 2
// interactive sessions using the canonical Workflow v3 filename timestamp
// layout (`<repo>-<YYYYMMDD-HHMMSSZ>-<4hex>`).
func GenerateStageID(repo string, now time.Time) string {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var rnd [2]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("%s-%s-%s", repo, now.UTC().Format(v3drive.TimestampLayout), hex.EncodeToString(rnd[:]))
}

func stagesDir(stateDir string) string {
	if strings.TrimSpace(stateDir) == "" {
		stateDir = DefaultStateDir
	}
	return filepath.Join(stateDir, "stages")
}

func stageStatePath(stateDir, stageID string) (string, error) {
	if !ValidStageID(stageID) {
		return "", fmt.Errorf("vmworker: invalid stage id %q", stageID)
	}
	return filepath.Join(stagesDir(stateDir), stageID+".json"), nil
}

// SaveStageState writes st atomically to `<stateDir>/stages/<stage-id>.json`.
func SaveStageState(stateDir string, st StageState) error {
	p, err := stageStatePath(stateDir, st.StageID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return fmt.Errorf("vmworker: create stages state dir: %w", err)
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return fsx.AtomicWrite(p, append(raw, '\n'), 0o600)
}

// LoadStageState reads `<stateDir>/stages/<stage-id>.json`. When the file does
// not exist, it returns `(StageState{}, false, nil)`.
func LoadStageState(stateDir, stageID string) (StageState, bool, error) {
	p, err := stageStatePath(stateDir, stageID)
	if err != nil {
		return StageState{}, false, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return StageState{}, false, nil
		}
		return StageState{}, false, fmt.Errorf("vmworker: read stage state %q: %w", p, err)
	}
	var st StageState
	if err := json.Unmarshal(raw, &st); err != nil {
		return StageState{}, false, fmt.Errorf("vmworker: decode stage state %q: %w", p, err)
	}
	return st, true, nil
}

// ListStageStates returns all persisted stage records under `<stateDir>/stages/`
// sorted chronologically by StartedAtUTC (then StageID).
func ListStageStates(stateDir string) ([]StageState, error) {
	dir := stagesDir(stateDir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("vmworker: read stages dir %q: %w", dir, err)
	}
	var out []StageState
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(dir, e.Name()))
		if rErr != nil {
			continue
		}
		var st StageState
		if json.Unmarshal(raw, &st) != nil || st.StageID == "" {
			continue
		}
		out = append(out, st)
	}
	slices.SortFunc(out, func(a, b StageState) int {
		if a.StartedAtUTC != b.StartedAtUTC {
			return strings.Compare(a.StartedAtUTC, b.StartedAtUTC)
		}
		return strings.Compare(a.StageID, b.StageID)
	})
	return out, nil
}

func shortSHA(sha string) string {
	s := strings.TrimSpace(sha)
	if len(s) > 7 {
		return s[:7]
	}
	return s
}
