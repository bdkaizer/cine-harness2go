// -*- mode: Bluespec; -*-
// Parallel ("agg") recursion state machine with width-2 interleaved concurrency (recursion.py:run_parallel).
module recursion_agg {
  import types.* from "./types"
  import ledger.* from "./ledger"
  import stage.* from "./stage"

  const K: int

  pure val PHASE_WIDTH: int = 2
  pure val BASE_TREE: TreeId = 0

  type AggPhase =
    | AggPhaseA_Propose
    | AggPhaseB_RollCands
    | AggPhaseC_Compose
    | AggPhaseD_RollFinals
    | AggDone

  pure def candLabel(idx: int): Label =
    // idx in 0 .. 2*K - 1: even -> LInv(idx/2 + 1), odd -> LDom(idx/2 + 1)
    val pairIdx = (idx / 2) + 1
    if (idx % 2 == 0) LInv(pairIdx) else LDom(pairIdx)

  pure def aggLabel(idx: int): Label =
    // idx in 0 .. K - 1 -> LAgg(idx + 1)
    LAgg(idx + 1)

  type AggState = {
    phase: AggPhase,
    led: List[LedgerEntry],
    // Phase A (0 .. 2*K - 1)
    candStages: int -> StageState,
    candStarted: Set[int],
    candInFlight: Set[int],
    candFinished: Set[int],
    // Phase B (0 .. 2*K - 1)
    candRollInFlight: Set[int],
    candRolled: Set[int],
    // Phase C (0 .. K - 1)
    aggStages: int -> StageState,
    aggPoolSize: int -> int,
    aggStarted: Set[int],
    aggInFlight: Set[int],
    aggFinished: Set[int],
    // Phase D (0 .. K - 1)
    aggRollInFlight: Set[int],
    aggRolled: Set[int],
    // Summary flags
    anyExecutionFailed: bool,
    modeOk: bool,
  }

  pure def initAggState: AggState =
    val baseLed = 1.to(K).fold(emptyLedger, (acc, i) => appendRollout(acc, LBase(i)))
    val cStages = 0.to(2 * K - 1).mapBy(idx => initStage(candLabel(idx), BASE_TREE))
    val aStages = 0.to(K - 1).mapBy(idx => initStage(aggLabel(idx), BASE_TREE))
    val aPools = 0.to(K - 1).mapBy(_ => 0)
    {
      phase: AggPhaseA_Propose,
      led: baseLed,
      candStages: cStages,
      candStarted: Set(),
      candInFlight: Set(),
      candFinished: Set(),
      candRollInFlight: Set(),
      candRolled: Set(),
      aggStages: aStages,
      aggPoolSize: aPools,
      aggStarted: Set(),
      aggInFlight: Set(),
      aggFinished: Set(),
      aggRollInFlight: Set(),
      aggRolled: Set(),
      anyExecutionFailed: false,
      modeOk: false,
    }

  // Phase A actions: launch up to PHASE_WIDTH candidate proposals, step any in-flight, drain in caller order.
  pure def canStartCand(st: AggState, idx: int): bool =
    st.phase == AggPhaseA_Propose
      and idx >= 0 and idx < 2 * K
      and not(st.candStarted.contains(idx))
      and st.candInFlight.size() < PHASE_WIDTH

  pure def startCand(st: AggState, idx: int): AggState = {
    ...st,
    candStarted: st.candStarted.union(Set(idx)),
    candInFlight: st.candInFlight.union(Set(idx)),
  }

  pure def canStepCand(st: AggState, idx: int): bool =
    st.phase == AggPhaseA_Propose and st.candInFlight.contains(idx)

  pure def stepCand(st: AggState, idx: int, out: StageAttemptOutcome, tries: int): AggState =
    val nextStage = stepStage(st.candStages.get(idx), out, tries)
    val doneNow = (nextStage.phase == StageDone)
    {
      ...st,
      candStages: st.candStages.set(idx, nextStage),
      candInFlight: if (doneNow) st.candInFlight.exclude(Set(idx)) else st.candInFlight,
      candFinished: if (doneNow) st.candFinished.union(Set(idx)) else st.candFinished,
      anyExecutionFailed: st.anyExecutionFailed or nextStage.executionFailed,
    }

  pure def canDrainPhaseA(st: AggState): bool =
    st.phase == AggPhaseA_Propose and st.candFinished.size() == 2 * K

  pure def drainPhaseA(st: AggState): AggState =
    // Record sessions in deterministic caller order 0 .. 2*K - 1 regardless of completion order.
    // Records totalTransportCalls (spentCalls: 0 for cached, up to STAGE_ATTEMPTS*TRANSPORT_ATTEMPTS).
    val nextLed = 0.to(2 * K - 1).fold(st.led, (acc, idx) =>
      val s = st.candStages.get(idx)
      appendSession(acc, s.label, s.totalTransportCalls)
    )
    { ...st, phase: AggPhaseB_RollCands, led: nextLed }

  // Phase B actions: roll out 2*K candidates with width 2, completing out-of-order, draining in caller order.
  pure def canStartCandRoll(st: AggState, idx: int): bool =
    st.phase == AggPhaseB_RollCands
      and idx >= 0 and idx < 2 * K
      and not(st.candRollInFlight.contains(idx))
      and not(st.candRolled.contains(idx))
      and st.candRollInFlight.size() < PHASE_WIDTH

  pure def startCandRoll(st: AggState, idx: int): AggState =
    { ...st, candRollInFlight: st.candRollInFlight.union(Set(idx)) }

  pure def canFinishCandRoll(st: AggState, idx: int): bool =
    st.phase == AggPhaseB_RollCands and st.candRollInFlight.contains(idx)

  pure def finishCandRoll(st: AggState, idx: int): AggState = {
    ...st,
    candRollInFlight: st.candRollInFlight.exclude(Set(idx)),
    candRolled: st.candRolled.union(Set(idx)),
  }

  pure def canDrainPhaseB(st: AggState): bool =
    st.phase == AggPhaseB_RollCands and st.candRolled.size() == 2 * K

  pure def drainPhaseB(st: AggState): AggState =
    val nextLed = 0.to(2 * K - 1).fold(st.led, (acc, idx) =>
      appendRollout(acc, candLabel(idx))
    )
    { ...st, phase: AggPhaseC_Compose, led: nextLed }

  // Phase C actions: compose K finals concurrently (width 2), each seeing all 2*K rolled candidates.
  pure def canStartAgg(st: AggState, idx: int): bool =
    st.phase == AggPhaseC_Compose
      and idx >= 0 and idx < K
      and not(st.aggStarted.contains(idx))
      and st.aggInFlight.size() < PHASE_WIDTH

  pure def startAgg(st: AggState, idx: int): AggState = {
    ...st,
    aggStarted: st.aggStarted.union(Set(idx)),
    aggInFlight: st.aggInFlight.union(Set(idx)),
    aggPoolSize: st.aggPoolSize.set(idx, st.candRolled.size()),
  }

  pure def canStepAgg(st: AggState, idx: int): bool =
    st.phase == AggPhaseC_Compose and st.aggInFlight.contains(idx)

  pure def stepAgg(st: AggState, idx: int, out: StageAttemptOutcome, tries: int): AggState =
    val nextStage = stepStage(st.aggStages.get(idx), out, tries)
    val doneNow = (nextStage.phase == StageDone)
    {
      ...st,
      aggStages: st.aggStages.set(idx, nextStage),
      aggInFlight: if (doneNow) st.aggInFlight.exclude(Set(idx)) else st.aggInFlight,
      aggFinished: if (doneNow) st.aggFinished.union(Set(idx)) else st.aggFinished,
      anyExecutionFailed: st.anyExecutionFailed or nextStage.executionFailed,
    }

  pure def canDrainPhaseC(st: AggState): bool =
    st.phase == AggPhaseC_Compose and st.aggFinished.size() == K

  pure def drainPhaseC(st: AggState): AggState =
    val nextLed = 0.to(K - 1).fold(st.led, (acc, idx) =>
      val s = st.aggStages.get(idx)
      appendSession(acc, s.label, s.totalTransportCalls)
    )
    { ...st, phase: AggPhaseD_RollFinals, led: nextLed }

  // Phase D actions: roll K final harnesses concurrently (width 2), then drain and finish.
  pure def canStartAggRoll(st: AggState, idx: int): bool =
    st.phase == AggPhaseD_RollFinals
      and idx >= 0 and idx < K
      and not(st.aggRollInFlight.contains(idx))
      and not(st.aggRolled.contains(idx))
      and st.aggRollInFlight.size() < PHASE_WIDTH

  pure def startAggRoll(st: AggState, idx: int): AggState =
    { ...st, aggRollInFlight: st.aggRollInFlight.union(Set(idx)) }

  pure def canFinishAggRoll(st: AggState, idx: int): bool =
    st.phase == AggPhaseD_RollFinals and st.aggRollInFlight.contains(idx)

  pure def finishAggRoll(st: AggState, idx: int): AggState = {
    ...st,
    aggRollInFlight: st.aggRollInFlight.exclude(Set(idx)),
    aggRolled: st.aggRolled.union(Set(idx)),
  }

  pure def canDrainPhaseD(st: AggState): bool =
    st.phase == AggPhaseD_RollFinals and st.aggRolled.size() == K

  pure def drainPhaseD(st: AggState): AggState =
    val nextLed = 0.to(K - 1).fold(st.led, (acc, idx) =>
      appendRollout(acc, aggLabel(idx))
    )
    {
      ...st,
      phase: AggDone,
      led: nextLed,
      modeOk: not(st.anyExecutionFailed),
    }

  // Invariants for parallel ("agg") recursion.
  pure def aggWidthBoundInv(st: AggState): bool =
    st.candInFlight.size() <= PHASE_WIDTH
      and st.candRollInFlight.size() <= PHASE_WIDTH
      and st.aggInFlight.size() <= PHASE_WIDTH
      and st.aggRollInFlight.size() <= PHASE_WIDTH

  pure def aggPhaseOrderingInv(st: AggState): bool =
    ((st.phase == AggPhaseA_Propose or st.phase == AggPhaseB_RollCands)
      implies (st.aggStarted.size() == 0 and st.aggRolled.size() == 0))
    and
    0.to(K - 1).forall(idx =>
      st.aggStarted.contains(idx) implies (st.aggPoolSize.get(idx) == 2 * K)
    )

  pure def aggBudgetIdentityInv(st: AggState): bool =
    (st.phase == AggDone) implies (
      assertIdentity(st.led, K)
        and sessionAttemptTotal(st.led) >= 0
        and sessionAttemptTotal(st.led) <= STAGE_ATTEMPTS * TRANSPORT_ATTEMPTS * expectedSessions(K)
    )

  pure def aggLedgerOrderIndependentInv(st: AggState): bool =
    (st.phase == AggDone) implies (
      rolloutLabels(st.led) == canonicalAggRollouts(K)
        and sessionLabels(st.led) == canonicalAggSessions(K)
    )

  pure def aggStagesSoundInv(st: AggState): bool =
    0.to(2 * K - 1).forall(idx => stageAllInv(st.candStages.get(idx)))
      and 0.to(K - 1).forall(idx => stageAllInv(st.aggStages.get(idx)))
      and ((st.phase == AggDone and st.anyExecutionFailed) implies not(st.modeOk))

  pure def aggAllInv(st: AggState): bool =
    aggWidthBoundInv(st)
      and aggPhaseOrderingInv(st)
      and aggBudgetIdentityInv(st)
      and aggLedgerOrderIndependentInv(st)
      and aggStagesSoundInv(st)
}
