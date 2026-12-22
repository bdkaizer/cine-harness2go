// Package substrate defines the solver-framework abstraction (`Install`,
// `RunRequest`, `Launcher`, `Substrate`) shared by Harness² benchmarks.
package substrate

import (
	"context"

	"github.com/bdkaizer/cine-harness2go/internal/core/spec"
	"github.com/bdkaizer/cine-harness2go/internal/core/tree"
)

// Install represents a staged, substrate-native harness directory ready to be
// overlaid onto a rollout workspace (`substrate/base.py:Install`).
type Install struct {
	StagingDir  string
	Fingerprint string
	Extras      map[string]string
}

// RunRequest describes one batch or single solver execution request handed to a
// benchmark launcher (`substrate/base.py:RunRequest`).
type RunRequest struct {
	TaskRef    string
	RunIDs     []string
	TimeoutSec int
}

// Launcher executes one or more solver rollouts using a staged Install and
// returns one run directory per entry in `req.RunIDs`.
type Launcher func(ctx context.Context, req RunRequest, install Install) ([]string, error)

// Substrate is the full solver framework interface (`AgySubstrate` in v1).
type Substrate interface {
	Name() string
	Surface() tree.SurfaceSpec
	Materialise(treeDir string, bs spec.BenchSpec, renderCtx map[string]string) (Install, error)
	Execute(ctx context.Context, taskRef string, install Install, runIDs []string, timeoutSec int) ([]string, error)
	ReadTrajectory(streamPath string, obsTrunc, maxChars, argsTrunc int) (string, error)
	Preflight(ctx context.Context) error
}
