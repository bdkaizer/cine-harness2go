// Package selection implements blind candidate output anonymization (`AnonID`,
// `AssignIDs`), pool filtering (`Pool`, `BuildPool`), fenced choice
// parsing (`ParseChoice`), deterministic fallback (`Fallback`), `k=1` trivial
// selection (`TrivialSelection`), and reflection parsing (`ParseExperience`).
package selection

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/core/library"
	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
	"github.com/bdkaizer/cine-harness2go/internal/detrand"
	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

var (
	rxWhy        = regexp.MustCompile(`(?s)<why>(.*?)</why>`)
	rxEdits      = regexp.MustCompile(`(?s)<edits>(.*?)</edits>`)
	rxExperience = regexp.MustCompile(`(?s)<experience>(.*?)</experience>`)
)

// Evidence types recorded on Selection.Evidence.
const (
	// EvidenceDeliverable indicates candidates were compared by rendered file deliverables.
	EvidenceDeliverable = "deliverable"
	// EvidenceTrajectory indicates state-deliverable fallback compared session transcripts.
	EvidenceTrajectory = "trajectory"
)

// Selection records the outcome of blind selection and post-adoption reflection
// for one `(taskID, mode, k)` run, matching `selection.json` and `summary.json`.
type Selection struct {
	TaskID           string              `json:"task_id"`
	Mode             string              `json:"mode"`
	K                int                 `json:"k"`
	ChosenID         string              `json:"chosen_id"`
	ChosenLabel      string              `json:"chosen_label"`
	ChosenRunID      string              `json:"chosen_run_id"`
	ChosenIsBase     bool                `json:"chosen_is_base"`
	Why              string              `json:"why"`
	IDMap            map[string]string   `json:"id_map"`
	Dropped          []string            `json:"dropped"`
	NCandidates      int                 `json:"n_candidates"`
	OK               bool                `json:"ok"`
	Fallback         bool                `json:"fallback"`
	Error            string              `json:"error"`
	USD              float64             `json:"usd"`
	Experience       *library.Experience `json:"experience,omitempty"`
	Trivial          bool                `json:"trivial"`
	Evidence         string              `json:"evidence"`
	SelectedAt       string              `json:"selected_at,omitempty"`
	ChosenRunDir     string              `json:"chosen_run_dir,omitempty"`
	ChosenTreeIsBase bool                `json:"chosen_tree_is_base,omitempty"`
	HarnessFP        string              `json:"harness_fingerprint,omitempty"`
}

// NewRecord initializes an empty Selection with non-nil slices/maps and default
// `Evidence = "deliverable"`.
func NewRecord(taskID, mode string, k int) Selection {
	return Selection{
		TaskID:   taskID,
		Mode:     mode,
		K:        k,
		IDMap:    make(map[string]string),
		Dropped:  make([]string, 0),
		Evidence: EvidenceDeliverable,
	}
}

// AnonID encodes a non-negative 0-based index as a bijective base-26 uppercase
// identifier (`0 -> "A"`, `25 -> "Z"`, `26 -> "AA"`, ...), matching `AnonIds.lean`.
func AnonID(index int) string {
	if index < 0 {
		return ""
	}
	var rev []byte
	n := index + 1
	for n > 0 {
		rem := (n - 1) % 26
		n = (n - 1) / 26
		rev = append(rev, byte('A'+rem))
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return string(rev)
}

// AssignIDs deterministically sorts labels, shuffles them using `detrand` seeded
// by `taskID|k|mode`, and pairs them with `AnonID(0..n-1)`.
func AssignIDs(labels []string, taskID string, k int, mode string) map[string]string {
	ordered := slices.Clone(labels)
	slices.Sort(ordered)
	seedMaterial := fmt.Sprintf("%s|%d|%s", taskID, k, mode)
	detrand.Shuffle(ordered, seedMaterial)

	out := make(map[string]string, len(ordered))
	for i, lbl := range ordered {
		out[AnonID(i)] = lbl
	}
	return out
}

// IsBaseLabel reports whether label names a shared base rollout (`base*`).
func IsBaseLabel(label string) bool {
	return strings.HasPrefix(label, "base")
}

// Pool extracts the `k` final candidate rollouts (`agg1..aggk` for
// `mode == "agg"`, else `c1..ck`) present in rollouts, excluding base rollouts.
func Pool(mode string, k int, rollouts map[string]spec.RunView) []spec.RunView {
	pfx := "c"
	if mode == "agg" {
		pfx = "agg"
	}
	out := make([]spec.RunView, 0, k)
	for i := 1; i <= k; i++ {
		lbl := fmt.Sprintf("%s%d", pfx, i)
		if rv, ok := rollouts[lbl]; ok {
			out = append(out, rv)
		}
	}
	return out
}

// CandidateInput supplies pre-rendered deliverable and optional trajectory text
// for pure pool construction (`SelectionSpec.BuildPool` in Dafny).
type CandidateInput struct {
	View            spec.RunView
	DeliverableText string
	DeliverableErr  string
	TrajectoryText  string
	TrajectoryErr   string
}

// PoolBuildResult holds the filtered pool, rendered candidate texts, dropped
// diagnostics, and selected evidence kind (`"deliverable"` or `"trajectory"`).
type PoolBuildResult struct {
	Pool      []spec.RunView
	Artifacts map[string]string
	Dropped   []string
	Evidence  string
}

// BuildPool filters candidates to delivered non-blank artifacts, falling back to
// non-blank session transcripts when `stateDeliverable` is true and no file
// deliverable survived (`SelectionSpec.BuildPool` in Dafny).
func BuildPool(cands []CandidateInput, stateDeliverable bool) PoolBuildResult {
	res := PoolBuildResult{
		Artifacts: make(map[string]string),
		Dropped:   make([]string, 0),
		Evidence:  EvidenceDeliverable,
	}
	for _, c := range cands {
		lbl := c.View.Label
		if !c.View.OK || !c.View.Delivered {
			res.Dropped = append(res.Dropped, lbl)
			continue
		}
		if c.DeliverableErr != "" {
			msg := fmt.Sprintf("%s (render failed: %s)", lbl, c.DeliverableErr)
			res.Dropped = append(res.Dropped, clipStr(msg, 200))
			continue
		}
		if strings.TrimSpace(c.DeliverableText) == "" {
			res.Dropped = append(res.Dropped, lbl)
			continue
		}
		res.Pool = append(res.Pool, c.View)
		res.Artifacts[lbl] = c.DeliverableText
	}

	if len(res.Pool) == 0 && len(cands) > 0 && stateDeliverable {
		var tPool []spec.RunView
		tArtifacts := make(map[string]string)
		inTPool := make(map[string]struct{})
		for _, c := range cands {
			lbl := c.View.Label
			if !c.View.OK {
				continue
			}
			if c.TrajectoryErr != "" {
				msg := fmt.Sprintf("%s (trajectory failed: %s)", lbl, c.TrajectoryErr)
				res.Dropped = append(res.Dropped, clipStr(msg, 200))
				continue
			}
			if strings.TrimSpace(c.TrajectoryText) == "" || strings.HasPrefix(c.TrajectoryText, "(no trajectory") {
				continue
			}
			tPool = append(tPool, c.View)
			tArtifacts[lbl] = "(this task produced no file deliverable; the candidate is shown as its own session transcript)\n\n" + c.TrajectoryText
			inTPool[lbl] = struct{}{}
		}
		if len(tPool) > 0 {
			res.Pool = tPool
			res.Artifacts = tArtifacts
			res.Evidence = EvidenceTrajectory
			filteredDropped := make([]string, 0, len(res.Dropped))
			for _, d := range res.Dropped {
				if _, promoted := inTPool[d]; !promoted {
					filteredDropped = append(filteredDropped, d)
				}
			}
			res.Dropped = filteredDropped
		}
	}
	return res
}

func isASCIIWs(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func isChoiceIDByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') ||
		(b >= '0' && b <= '9') || b == '_' || b == '-'
}

// ExtractFirstChoiceID scans reply for the first well-formed ```` ```choice <ID> ``` ````
// fence, matching `SelectionSpec.ExtractFirstChoiceId` in Dafny.
func ExtractFirstChoiceID(reply string) (string, bool) {
	const openFence = "```choice"
	const closeFence = "```"
	for pos := 0; pos+len(openFence) <= len(reply); pos++ {
		if reply[pos:pos+len(openFence)] != openFence {
			continue
		}
		idStart := pos + len(openFence)
		for idStart < len(reply) && isASCIIWs(reply[idStart]) {
			idStart++
		}
		idEnd := idStart
		for idEnd < len(reply) && isChoiceIDByte(reply[idEnd]) {
			idEnd++
		}
		closePos := idEnd
		for closePos < len(reply) && isASCIIWs(reply[closePos]) {
			closePos++
		}
		if idEnd > idStart && closePos+len(closeFence) <= len(reply) && reply[closePos:closePos+len(closeFence)] == closeFence {
			return reply[idStart:idEnd], true
		}
	}
	return "", false
}

// ParseChoice extracts the first fenced choice ID from reply and resolves it
// through idMap. It is guaranteed never to return an unmapped candidate ID or
// a label outside `idMap` (`SelectionSpec.ParseChoice` in Dafny).
func ParseChoice(reply string, idMap map[string]string) (chosenID, chosenLabel string, ok bool) {
	anonID, found := ExtractFirstChoiceID(reply)
	if !found {
		return "", "", false
	}
	lbl, exists := idMap[anonID]
	if !exists {
		return "", "", false
	}
	return anonID, lbl, true
}

// ExtractWhy extracts `<why>...</why>` reasoning from a selector reply, clipped to 2000 bytes.
func ExtractWhy(reply string) string {
	m := rxWhy.FindStringSubmatch(reply)
	if len(m) != 2 {
		return ""
	}
	return clipStr(strings.TrimSpace(m[1]), 2000)
}

// Fallback selects the neutral fallback label from non-empty pool labels:
// lexicographically first `base*` label if present, else lexicographically first
// label in pool when `poolKind == "finals"`, else `("", false)` (`SelectionSpec.Fallback` in Dafny).
func Fallback(poolLabels []string, poolKind string) (string, bool) {
	if len(poolLabels) == 0 {
		return "", false
	}
	var bases []string
	for _, lbl := range poolLabels {
		if IsBaseLabel(lbl) {
			bases = append(bases, lbl)
		}
	}
	if len(bases) > 0 {
		slices.Sort(bases)
		return bases[0], true
	}
	if poolKind == "finals" {
		sorted := slices.Clone(poolLabels)
		slices.Sort(sorted)
		return sorted[0], true
	}
	return "", false
}

// Persist writes `<root>/selection.json` atomically; on disk error it marks
// `sel.OK = false` and appends the failure reason to `sel.Error` (matching `selection.py:_persist`).
func Persist(sel *Selection, root, chosenRunDir string) {
	sel.ChosenRunDir = chosenRunDir
	if err := os.MkdirAll(root, 0o755); err != nil {
		sel.OK = false
		sel.Error = clipStr(sel.Error+" | could not persist selection: "+err.Error(), 400)
		return
	}
	encoded, err := json.MarshalIndent(sel, "", "  ")
	if err != nil {
		sel.OK = false
		sel.Error = clipStr(sel.Error+" | could not marshal selection: "+err.Error(), 400)
		return
	}
	encoded = append(encoded, '\n')
	if err := fsx.AtomicWrite(filepath.Join(root, "selection.json"), encoded, 0o644); err != nil {
		sel.OK = false
		sel.Error = clipStr(sel.Error+" | could not persist selection: "+err.Error(), 400)
	}
}

// TrivialSelection delivers a single `k=1` final candidate without invoking a
// selector model session, writing `<workDir>/selection/<mode><k>/selection.json`.
func TrivialSelection(
	taskID string,
	k int,
	mode string,
	cands []CandidateInput,
	stateDeliverable bool,
	workDir string,
) (Selection, error) {
	if len(cands) > 1 {
		return Selection{}, fmt.Errorf("selection: trivial_selection expects at most 1 candidate, got %d", len(cands))
	}
	sel := NewRecord(taskID, mode, k)
	sel.Trivial = true

	built := BuildPool(cands, stateDeliverable)
	sel.Dropped = built.Dropped
	sel.Evidence = built.Evidence
	sel.NCandidates = len(built.Pool)
	if len(built.Pool) == 0 {
		sel.Error = "no candidate produced an artifact (finals-only pool has no base fallback)"
		return sel, nil
	}

	rv := built.Pool[0]
	sel.OK = true
	sel.ChosenID = "A"
	sel.ChosenLabel = rv.Label
	sel.IDMap = map[string]string{"A": rv.Label}
	sel.ChosenRunID = rv.RunID
	sel.ChosenIsBase = IsBaseLabel(rv.Label)
	sel.Why = "trivial pool: single final at k=1; delivered without a selector session"

	selRoot := filepath.Join(workDir, "selection", fmt.Sprintf("%s%d", mode, k))
	_ = os.RemoveAll(selRoot) // Best-effort clear of prior selection directory before atomic write.
	Persist(&sel, selRoot, rv.RunDir)
	return sel, nil
}

// ParseExperience extracts `<edits>` and `<experience>` blocks from a reflection
// reply, enforcing non-empty `cue`/`lesson`/`evidence` and running the grader-verdict
// tripwire (`selection.py:_distil`).
func ParseExperience(replyText string) (editsBody string, exp *library.Experience, err error) {
	if em := rxEdits.FindStringSubmatch(replyText); len(em) == 2 {
		editsBody = strings.TrimSpace(em[1])
	}
	xm := rxExperience.FindStringSubmatch(replyText)
	if len(xm) != 2 {
		return editsBody, nil, nil
	}

	parsed := &library.Experience{}
	for _, line := range strings.Split(strings.TrimSpace(xm[1]), "\n") {
		kRaw, vRaw, hasColon := strings.Cut(line, ":")
		if !hasColon {
			continue
		}
		v := strings.TrimSpace(vRaw)
		switch strings.ToLower(strings.TrimSpace(kRaw)) {
		case "cue":
			parsed.Cue = v
		case "lesson":
			parsed.Lesson = v
		case "evidence":
			parsed.Evidence = v
		case "confidence":
			parsed.Confidence = v
		}
	}
	if !library.HasExperience(parsed) {
		return editsBody, nil, nil
	}
	parsed.Edits = editsBody

	rawJSON, mErr := json.Marshal(parsed)
	if mErr != nil {
		return editsBody, nil, mErr
	}
	if vErr := tree.AssertTreeHasNoGraderVerdicts(tree.Tree{
		"EXPERIENCE.md": string(rawJSON),
	}); vErr != nil {
		return editsBody, nil, vErr
	}
	return editsBody, parsed, nil
}

func clipStr(s string, maxRunes int) string {
	if len(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes])
}
