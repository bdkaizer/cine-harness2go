// -*- mode: Bluespec; -*-
// Sequential ("seq") recursion state machine over rounds t = 1..K (recursion.py:run_sequential).
module recursion_seq {
  import types.* from "./types"
  import ledger.* from "./ledger"
  import stage.* from "./stage"

  const K: int

  pure val BASE_TREE: TreeId = 0

  type SeqPhase =
    | SeqProposePair
    | SeqRollPair
    | SeqCompose
    | SeqRollCompose
    | SeqDone

  type SeqState = {
    roundT: int,
    phase: SeqPhase,
    led: List[LedgerEntry],
    currentCheckpoint: TreeId,
    checkpointByRound: int -> TreeId, // round 0 -> BASE_TREE, round t -> c_t.resultTree
    historyLabels: List[Label],       // accumulated pool entering roundT
    composePoolLabels: List[Label],   // pool seen by c_t (history + inv_t + dom_t)
    invStage: StageState,
    domStage: StageState,
    composeStage: StageState,
    invRolled: bool,
    domRolled: bool,
    anyExecutionFailed: bool,
    modeOk: bool,
  }

  pure def initSeqState: SeqState = {
    roundT: 1,
    phase: SeqProposePair,
    led: 1.to(K).fold(emptyLedger, (acc, i) => appendRollout(acc, LBase(i))),
    currentCheckpoint: BASE_TREE,
    checkpointByRound: 0.to(K).mapBy(_ => BASE_TREE),
    historyLabels: List(),
    composePoolLabels: List(),
    invStage: initStage(LInv(1), BASE_TREE),
    domStage: initStage(LDom(1), BASE_TREE),
    composeStage: initStage(LC(1), BASE_TREE),
    invRolled: false,
    domRolled: false,
    anyExecutionFailed: false,
    modeOk: false,
  }

  // Concurrent width-2 proposal pair (inv_t || dom_t) in round t.
  pure def canStepSeqInv(st: SeqState): bool =
    st.phase == SeqProposePair and st.invStage.phase != StageDone

  pure def stepSeqInv(st: SeqState, out: StageAttemptOutcome, tries: int): SeqState =
    val nextSt = stepStage(st.invStage, out, tries)
    {
      ...st,
      invStage: nextSt,
      anyExecutionFailed: st.anyExecutionFailed or nextSt.executionFailed,
    }

  pure def canStepSeqDom(st: SeqState): bool =
    st.phase == SeqProposePair and st.domStage.phase != StageDone

  pure def stepSeqDom(st: SeqState, out: StageAttemptOutcome, tries: int): SeqState =
    val nextSt = stepStage(st.domStage, out, tries)
    {
      ...st,
      domStage: nextSt,
      anyExecutionFailed: st.anyExecutionFailed or nextSt.executionFailed,
    }

  pure def canDrainSeqPair(st: SeqState): bool =
    st.phase == SeqProposePair
      and st.invStage.phase == StageDone
      and st.domStage.phase == StageDone

  pure def drainSeqPair(st: SeqState): SeqState =
    // Recorded in deterministic caller order: inv_t then dom_t.
    // Records totalTransportCalls (spentCalls: 0 for cached, up to STAGE_ATTEMPTS*TRANSPORT_ATTEMPTS).
    val led1 = appendSession(st.led, LInv(st.roundT), st.invStage.totalTransportCalls)
    val led2 = appendSession(led1, LDom(st.roundT), st.domStage.totalTransportCalls)
    {
      ...st,
      phase: SeqRollPair,
      led: led2,
      invRolled: false,
      domRolled: false,
    }

  // Concurrent width-2 rollouts for inv_t and dom_t.
  pure def canRollSeqInv(st: SeqState): bool =
    st.phase == SeqRollPair and not(st.invRolled)

  pure def rollSeqInv(st: SeqState): SeqState =
    { ...st, invRolled: true }

  pure def canRollSeqDom(st: SeqState): bool =
    st.phase == SeqRollPair and not(st.domRolled)

  pure def rollSeqDom(st: SeqState): SeqState =
    { ...st, domRolled: true }

  pure def canDrainSeqRollPair(st: SeqState): bool =
    st.phase == SeqRollPair and st.invRolled and st.domRolled

  pure def drainSeqRollPair(st: SeqState): SeqState =
    val led1 = appendRollout(st.led, LInv(st.roundT))
    val led2 = appendRollout(led1, LDom(st.roundT))
    val rPool = st.historyLabels.append(LInv(st.roundT)).append(LDom(st.roundT))
    {
      ...st,
      phase: SeqCompose,
      led: led2,
      composePoolLabels: rPool,
      composeStage: initStage(LC(st.roundT), st.currentCheckpoint),
    }

  // Serial checkpoint composition c_t.
  pure def canStepSeqCompose(st: SeqState): bool =
    st.phase == SeqCompose and st.composeStage.phase != StageDone

  pure def stepSeqCompose(st: SeqState, out: StageAttemptOutcome, tries: int): SeqState =
    val nextSt = stepStage(st.composeStage, out, tries)
    {
      ...st,
      composeStage: nextSt,
      anyExecutionFailed: st.anyExecutionFailed or nextSt.executionFailed,
    }

  pure def canDrainSeqCompose(st: SeqState): bool =
    st.phase == SeqCompose and st.composeStage.phase == StageDone

  pure def drainSeqCompose(st: SeqState): SeqState = {
    ...st,
    phase: SeqRollCompose,
    led: appendSession(st.led, LC(st.roundT), st.composeStage.totalTransportCalls),
  }

  // Serial rollout of checkpoint c_t and advance to round t+1 or completion.
  pure def canRollSeqCompose(st: SeqState): bool =
    st.phase == SeqRollCompose

  pure def rollSeqCompose(st: SeqState): SeqState =
    val nextLed = appendRollout(st.led, LC(st.roundT))
    val nextTree = st.composeStage.resultTree
    val nextCpMap = st.checkpointByRound.set(st.roundT, nextTree)
    val nextHist = st.composePoolLabels.append(LC(st.roundT))
    if (st.roundT >= K) {
      {
        ...st,
        phase: SeqDone,
        led: nextLed,
        currentCheckpoint: nextTree,
        checkpointByRound: nextCpMap,
        historyLabels: nextHist,
        modeOk: not(st.anyExecutionFailed),
      }
    } else {
      val nextT = st.roundT + 1
      {
        ...st,
        roundT: nextT,
        phase: SeqProposePair,
        led: nextLed,
        currentCheckpoint: nextTree,
        checkpointByRound: nextCpMap,
        historyLabels: nextHist,
        invStage: initStage(LInv(nextT), nextTree),
        domStage: initStage(LDom(nextT), nextTree),
        composeStage: initStage(LC(nextT), nextTree),
        invRolled: false,
        domRolled: false,
      }
    }

  // Invariants for sequential ("seq") recursion.
  pure def seqBudgetIdentityInv(st: SeqState): bool =
    (st.phase == SeqDone) implies (
      assertIdentity(st.led, K)
        and rolloutLabels(st.led) == canonicalSeqRollouts(K)
        and sessionLabels(st.led) == canonicalSeqSessions(K)
        and sessionAttemptTotal(st.led) >= 0
        and sessionAttemptTotal(st.led) <= STAGE_ATTEMPTS * TRANSPORT_ATTEMPTS * expectedSessions(K)
    )

  pure def seqCheckpointChainInv(st: SeqState): bool =
    val expectedFallback = st.checkpointByRound.get(st.roundT - 1)
    (st.roundT >= 1 and st.roundT <= K)
      and (st.phase != SeqDone implies (
        st.currentCheckpoint == expectedFallback
          and st.invStage.fallbackTree == expectedFallback
          and st.domStage.fallbackTree == expectedFallback
          and st.composeStage.fallbackTree == expectedFallback
      ))

  pure def seqEvidenceMonotoneInv(st: SeqState): bool =
    if (st.phase == SeqDone) {
      st.historyLabels.length() == 3 * K
    } else {
      st.historyLabels.length() == 3 * (st.roundT - 1)
        and ((st.phase == SeqCompose or st.phase == SeqRollCompose) implies
          (st.composePoolLabels == st.historyLabels.append(LInv(st.roundT)).append(LDom(st.roundT))))
    }

  pure def seqStagesSoundInv(st: SeqState): bool =
    stageAllInv(st.invStage)
      and stageAllInv(st.domStage)
      and stageAllInv(st.composeStage)
      and ((st.phase == SeqDone and st.anyExecutionFailed) implies not(st.modeOk))

  pure def seqAllInv(st: SeqState): bool =
    seqBudgetIdentityInv(st)
      and seqCheckpointChainInv(st)
      and seqEvidenceMonotoneInv(st)
      and seqStagesSoundInv(st)
}
