// Package bench defines the Go BenchmarkAdapter seam and optional capability
// interfaces that benchmark implementations (in-process or external JSON-RPC)
// provide to the Harness² core engines.
package bench

import (
	"context"

	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

// SubstrateLike exposes the solver substrate name and editable surface schema
// required by core validation and prompt construction.
type SubstrateLike interface {
	Name() string
	Surface() tree.SurfaceSpec
}

// BenchmarkAdapter is the boundary between the Harness² method and a benchmark.
// Nothing in BenchmarkAdapter carries method logic, and Score is invoked solely
// by `internal/core/judge` after selection has committed.
type BenchmarkAdapter interface {
	Spec() spec.BenchSpec
	Substrate() SubstrateLike

	// Tasks returns task IDs for split (e.g. "all") in stable reproducible order.
	Tasks(split string) ([]string, error)
	// DomainOf returns the grouping domain (practice area, role, sector) of taskID.
	DomainOf(taskID string) string
	// TaskPrompt returns the solver-facing prompt for taskID with rubric stripped.
	TaskPrompt(taskID string) string

	// Execute runs one solver rollout idempotently by runID and returns its runDir.
	// An empty harnessDir ("") requests the unmodified base harness.
	Execute(ctx context.Context, taskID, harnessDir, runID string, timeoutSec int) (string, error)
	// Delivered reports whether runDir produced the task's expected artifact.
	Delivered(runDir string) bool
	// Trajectory renders runDir's execution log in the shared [ACTION]/[OBSERVATION]/[ERROR] grammar.
	Trajectory(runDir string, obsTrunc int) (string, error)
	// DeliverableText extracts the primary artifact text from agent-authored bytes in runDir.
	DeliverableText(runDir string) (string, error)

	// BaseHarness returns the directory path holding the unmodified starting c1..c8 tree.
	BaseHarness() string
	// ValidateTree enforces benchmark-specific invariants on an edited harness tree.
	ValidateTree(t tree.Tree) error

	// Score grades one finished runDir post-hoc. A nil map with nil error (or non-nil error)
	// indicates judge unavailability and is never cached as a zero score.
	Score(ctx context.Context, runDir, taskID string) (map[string]any, error)
}

// TaskFilesProvider is an optional capability implemented by adapters whose
// tasks supply a source-material directory.
type TaskFilesProvider interface {
	TaskFiles(taskID string) string
}

// DeliverableFilesProvider is an optional capability returning per-artifact
// extracted text (`filename -> text`) for multi-file deliverables.
type DeliverableFilesProvider interface {
	DeliverableFiles(runDir string) (map[string]string, error)
}

// DeliverableListingProvider is an optional capability returning produced
// artifact names when `BenchSpec.ProposerDeliverables == "names"`.
type DeliverableListingProvider interface {
	DeliverableListing(runDir string) ([]string, error)
}

// DeliverableImagesProvider is an optional capability returning up to 8 image
// paths rendered from the rollout's deliverable set.
type DeliverableImagesProvider interface {
	DeliverableImages(runDir string) []string
}

// DeliverableAssetsProvider is an optional capability returning binary/raw
// asset paths and selector wording customization.
type DeliverableAssetsProvider interface {
	DeliverableAssets(runDir string) []string
	DeliverableAssetsReferenceOnly() bool
	DeliverableAssetsNote(names []string) string
	DeliverableAssetsLine(shown string) string
}

// PromptsForProvider is an optional capability supplying task-specific prompt
// overlays (`spec.py:resolve_prompts`).
type PromptsForProvider interface {
	PromptsFor(taskID string) spec.BenchPrompts
}

// ReferenceDomainOrderProvider is an optional capability supplying a benchmark's
// frozen canonical domain ordering when `seed == nil` (`schedule.py:171`).
type ReferenceDomainOrderProvider interface {
	ReferenceDomainOrder() []string
}

// ArtifactsIntactProvider is an optional capability verifying that cached
// execution artifacts inside runDir have not been tampered with (`schedule.py:447`).
type ArtifactsIntactProvider interface {
	ArtifactsIntact(runDir string) bool
}

// ExecuteManyProvider is an optional capability batching multiple independent
// rollouts against the same harnessDir (`schedule.py:480`).
type ExecuteManyProvider interface {
	ExecuteMany(ctx context.Context, taskID, harnessDir string, runIDs []string) ([]string, error)
}

// TransportErrorProvider is an optional capability implemented by out-of-process
// adapters (such as `extcmd.Adapter`) exposing sticky fatal IPC/transport errors
// encountered during no-error interface methods (`DomainOf`, `TaskPrompt`, `Delivered`).
type TransportErrorProvider interface {
	TransportErr() error
}

// ResolvePrompts returns task-specific BenchPrompts if adapter implements
// PromptsForProvider, otherwise `adapter.Spec().Prompts`.
func ResolvePrompts(adapter BenchmarkAdapter, taskID string) spec.BenchPrompts {
	if p, ok := adapter.(PromptsForProvider); ok {
		return p.PromptsFor(taskID)
	}
	return adapter.Spec().Prompts
}
