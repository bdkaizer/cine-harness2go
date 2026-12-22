// -*- mode: Bluespec; -*-
// Core domain types for Harness² formal state-machine specification.
// Models pure control/budget/isolation state only (no OS, JSON, or CLI I/O).
module types {
  // Recursion mode: parallel aggregation ("agg") vs sequential checkpoints ("seq").
  type Mode = ModeAgg | ModeSeq

  // Canonical rollout and proposer-session labels.
  type Label =
    | LBase(int)
    | LInv(int)
    | LDom(int)
    | LAgg(int)
    | LC(int)

  // Abstract identifier for an immutable harness component tree snapshot.
  // 0 denotes the unmodified base harness; positive integers denote distinct edits.
  type TreeId = int

  // Information-flow taint lattice enforcing the answer-free boundary.
  type Taint = Clean | Grader

  // Nondeterministic outcome of a single proposer attempt in _run_stage.
  type StageAttemptOutcome =
    | OutValid(TreeId)       // Validated on-surface edit
    | OutKeptBase            // Validated KEEP_BASE (identical to fallback)
    | OutInvalid(TreeId)     // On-surface edit rejected by validator (kept for retry)
    | OutOffSurface(TreeId)  // Off-surface files present (on-surface part kept for retry)
    | OutEmpty               // Missing or empty harvested harness directory
    | OutTransportFail       // Transport attempts exhausted (ProposerError)

  // Completed stage summary recorded by recursion.
  type StageRecord = {
    label: Label,
    tree: TreeId,
    fellBack: bool,
    keptBase: bool,
    executionFailed: bool,
    attempts: int,
    transportCalls: int,
  }

  // Ledger entry kind.
  type EntryKind = KindRollout | KindSession

  // Single append-only ledger entry.
  type LedgerEntry = {
    kind: EntryKind,
    label: Label,
    attempts: int,
  }

  // Task summary status values matching schedule.py.
  type TaskStatus =
    | StPending
    | StBaseFailed
    | StPartial
    | StOk
    | StSkipped

  // Blind selection outcome for one (task, mode).
  type SelectionRecord = {
    ok: bool,
    fallback: bool,
    trivial: bool,
    chosenLabel: Label,
    chosenTreeFp: int,
    hasExperience: bool,
  }
}
