package tree

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bdkaizer/cine-harness2go/internal/fsx"
)

// GraderVerdictMarkers lists evaluation output substrings that must never enter
// model-visible evidence or an adopted harness tree.
var GraderVerdictMarkers = []string{
	"deterministic_eval_summary",
	"deterministic_eval_result",
	"judge_scope_and_deterministic_status",
	"Judge findings on the rendered result",
	`"passed_count"`,
	`"pass_rate"`,
	`"test_pass_rate"`,
}

var markerScanSuffixes = []string{
	".md", ".txt", ".json", ".csv", ".tsv", ".yaml", ".yml",
	".html", ".htm", ".log", ".py", ".js", ".ts", ".tsx", ".jsx",
	".go", ".sql", ".rb", ".rs", ".c", ".h", ".cpp",
	".sh", ".xml", ".ini", ".toml", ".patch", ".diff", "",
}

func shouldScanContent(rel string) bool {
	ext := strings.ToLower(filepath.Ext(rel))
	return slices.Contains(markerScanSuffixes, ext)
}

// AssertTreeHasNoGraderVerdicts scans all filenames and text contents of t for
// GraderVerdictMarkers and returns an error on the first leak found.
func AssertTreeHasNoGraderVerdicts(t Tree) error {
	keys := make([]string, 0, len(t))
	for k := range t {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	for _, rel := range keys {
		for _, m := range GraderVerdictMarkers {
			if strings.Contains(rel, m) {
				return fmt.Errorf(
					"harness file %q has grader-verdict marker %q in its NAME; rename it",
					rel, m,
				)
			}
		}
		if !shouldScanContent(rel) {
			continue
		}
		body := t[rel]
		for _, m := range GraderVerdictMarkers {
			if idx := strings.Index(body, m); idx >= 0 {
				lo := max(0, idx-60)
				hi := min(len(body), idx+120)
				return fmt.Errorf(
					"harness file %q contains grader-verdict marker %q at offset %d (%q)",
					rel, m, idx, body[lo:hi],
				)
			}
		}
	}
	return nil
}

// AssertDirHasNoGraderVerdicts walks root and rejects any filename or text file
// body containing a string in GraderVerdictMarkers.
func AssertDirHasNoGraderVerdicts(root string) error {
	rels, err := fsx.WalkFiles(root, nil)
	if err != nil || len(rels) == 0 {
		return err
	}
	for _, rel := range rels {
		for _, m := range GraderVerdictMarkers {
			if strings.Contains(rel, m) {
				return fmt.Errorf(
					"grader verdict would enter model context: %q matched marker %q in its NAME",
					rel, m,
				)
			}
		}
		if !shouldScanContent(rel) {
			continue
		}
		raw, readErr := readFileLossyUTF8(filepath.Join(root, filepath.FromSlash(rel)))
		if readErr != nil {
			continue
		}
		for _, m := range GraderVerdictMarkers {
			if idx := strings.Index(raw, m); idx >= 0 {
				lo := max(0, idx-60)
				hi := min(len(raw), idx+120)
				return fmt.Errorf(
					"grader verdict would enter model context: %q contains marker %q at offset %d (%q)",
					rel, m, idx, raw[lo:hi],
				)
			}
		}
	}
	return nil
}
