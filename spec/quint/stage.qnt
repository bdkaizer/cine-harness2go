// -*- mode: Bluespec; -*-
// Stage retry, rejected-edit carry-over, and fallback state machine (recursion.py:_run_stage).
module stage {
  import types.* from "./types"

  pure val STAGE_ATTEMPTS: int = 2
  pure val TRANSPORT_ATTEMPTS: int = 2

  type StagePhase =
    | StageIdle
    | StageAttempt1
    | StageAttempt2
    | StageDone

  type StageState = {
    label: Label,
    phase: StagePhase,
    fallbackTree: TreeId,
    workingTree: TreeId,      // What currently sits in context/harness/ for the next attempt
    attempt1Input: TreeId,    // Snapshot of context/harness/ seen by attempt 1
    attempt2Input: TreeId,    // Snapshot of context/harness/ seen by attempt 2
    attempt1Rejected: int,    // -1 if none, else rejected TreeId written back for retry
    stageAttempts: int,       // Number of stage loop iterations executed (1..2)
    lastTransportTries: int,  // Non-cached transport calls in last attempt (0 if cached, else 1..2)
    totalTransportCalls: int, // Sum of non-cached transport calls (matches Python Stage.attempts: 0..4)
    resultTree: TreeId,
    fellBack: bool,
    keptBase: bool,
    executionFailed: bool,
  }

  pure def initStage(lbl: Label, fallback: TreeId): StageState = {
    label: lbl,
    phase: StageAttempt1,
    fallbackTree: fallback,
    workingTree: fallback,
    attempt1Input: fallback,
    attempt2Input: -1,
    attempt1Rejected: -1,
    stageAttempts: 0,
    lastTransportTries: 0,
    totalTransportCalls: 0,
    resultTree: fallback,
    fellBack: false,
    keptBase: false,
    executionFailed: false,
  }

  // Step one attempt of a stage given an outcome and transport attempt count (1..2).
  // Mirrors recursion.py:141-262 including fix #33 (keep rejected attempt's on-surface
  // edits in context/harness/ for retry) and fix #110 (ProposerError breaks stage loop
  // immediately and marks execution_failed=True).
  pure def stepStage(st: StageState, outcome: StageAttemptOutcome, transportTries: int): StageState =
    match st.phase {
      | StageAttempt1 =>
        match outcome {
          | OutValid(newTree) => {
              ...st,
              phase: StageDone,
              attempt1Input: st.workingTree,
              stageAttempts: 1,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
              resultTree: newTree,
              fellBack: false,
              keptBase: (newTree == st.fallbackTree),
              executionFailed: false,
            }
          | OutKeptBase => {
              ...st,
              phase: StageDone,
              attempt1Input: st.workingTree,
              stageAttempts: 1,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
              resultTree: st.fallbackTree,
              fellBack: false,
              keptBase: true,
              executionFailed: false,
            }
          | OutInvalid(rejTree) => {
              ...st,
              phase: StageAttempt2,
              attempt1Input: st.workingTree,
              workingTree: rejTree,
              attempt1Rejected: rejTree,
              stageAttempts: 1,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
            }
          | OutOffSurface(rejTree) => {
              ...st,
              phase: StageAttempt2,
              attempt1Input: st.workingTree,
              workingTree: rejTree,
              attempt1Rejected: rejTree,
              stageAttempts: 1,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
            }
          | OutEmpty => {
              ...st,
              phase: StageAttempt2,
              attempt1Input: st.workingTree,
              attempt1Rejected: -1,
              stageAttempts: 1,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
            }
          | OutTransportFail => {
              // Transport exhaustion uses all TRANSPORT_ATTEMPTS and aborts stage loop.
              ...st,
              phase: StageDone,
              attempt1Input: st.workingTree,
              stageAttempts: 1,
              lastTransportTries: TRANSPORT_ATTEMPTS,
              totalTransportCalls: st.totalTransportCalls + TRANSPORT_ATTEMPTS,
              resultTree: st.fallbackTree,
              fellBack: true,
              keptBase: false,
              executionFailed: true,
            }
        }

      | StageAttempt2 =>
        match outcome {
          | OutValid(newTree) => {
              ...st,
              phase: StageDone,
              attempt2Input: st.workingTree,
              stageAttempts: 2,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
              resultTree: newTree,
              fellBack: false,
              keptBase: (newTree == st.fallbackTree),
              executionFailed: false,
            }
          | OutKeptBase => {
              ...st,
              phase: StageDone,
              attempt2Input: st.workingTree,
              stageAttempts: 2,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
              resultTree: st.fallbackTree,
              fellBack: false,
              keptBase: true,
              executionFailed: false,
            }
          | OutTransportFail => {
              ...st,
              phase: StageDone,
              attempt2Input: st.workingTree,
              stageAttempts: 2,
              lastTransportTries: TRANSPORT_ATTEMPTS,
              totalTransportCalls: st.totalTransportCalls + TRANSPORT_ATTEMPTS,
              resultTree: st.fallbackTree,
              fellBack: true,
              keptBase: false,
              executionFailed: true,
            }
          | _ => {
              // Second validation failure deterministically inherits fallbackTree.
              ...st,
              phase: StageDone,
              attempt2Input: st.workingTree,
              stageAttempts: 2,
              lastTransportTries: transportTries,
              totalTransportCalls: st.totalTransportCalls + transportTries,
              resultTree: st.fallbackTree,
              fellBack: true,
              keptBase: false,
              executionFailed: false,
            }
        }

      | _ => st
    }

  pure def toStageRecord(st: StageState): StageRecord = {
    label: st.label,
    tree: st.resultTree,
    fellBack: st.fellBack,
    keptBase: st.keptBase,
    executionFailed: st.executionFailed,
    attempts: st.stageAttempts,
    transportCalls: st.totalTransportCalls,
  }

  // Stage-level invariants.
  // Note: stageAttempts (∈ {1,2} when done) is distinct from totalTransportCalls (spentCalls ∈ [0,4],
  // 0 when cached), matching Python recursion.py:205,210 where Stage.attempts tracks spent_calls.
  pure def stageRetryBoundInv(st: StageState): bool =
    st.stageAttempts >= 0
      and st.stageAttempts <= STAGE_ATTEMPTS
      and st.lastTransportTries >= 0
      and st.lastTransportTries <= TRANSPORT_ATTEMPTS
      and st.totalTransportCalls >= 0
      and st.totalTransportCalls <= STAGE_ATTEMPTS * TRANSPORT_ATTEMPTS

  pure def stageFallbackDeterministicInv(st: StageState): bool =
    (st.phase == StageDone and st.fellBack) implies (st.resultTree == st.fallbackTree)

  pure def stageTransportFailMarksInv(st: StageState): bool =
    st.executionFailed implies (st.phase == StageDone and st.fellBack)

  pure def stageRetrySeesRejectedInv(st: StageState): bool =
    (st.stageAttempts == 2 and st.attempt1Rejected != -1)
      implies (st.attempt2Input == st.attempt1Rejected)

  pure def stageAllInv(st: StageState): bool =
    stageRetryBoundInv(st)
      and stageFallbackDeterministicInv(st)
      and stageTransportFailMarksInv(st)
      and stageRetrySeesRejectedInv(st)
}
