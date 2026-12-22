// -*- mode: Bluespec; -*-
// Top-level composed Harness² specification and concrete instances for K in {1, 2, 3}.
module harness2 {
  import types.* from "./types"
  import ledger.* from "./ledger"
  import stage.* from "./stage"
  import runmark.* from "./runmark"
  import answer_free.* from "./answer_free"

  const K: int

  import recursion_agg(K = K) as Agg from "./recursion_agg"
  import recursion_seq(K = K) as Seq from "./recursion_seq"
  import schedule(K = K) as Sched from "./schedule"

  var aggSt: Agg::AggState
  var seqSt: Seq::SeqState
  var schedSt: Sched::ScheduleState
  var slotSt: RunSlot
  var taintSt: TaintState

  pure val OUTCOMES: Set[StageAttemptOutcome] = Set(
    OutValid(1),
    OutValid(2),
    OutKeptBase,
    OutInvalid(11),
    OutOffSurface(12),
    OutEmpty,
    OutTransportFail
  )

  action init = all {
    aggSt' = Agg::initAggState,
    seqSt' = Seq::initSeqState,
    schedSt' = Sched::initScheduleState,
    slotSt' = initRunSlot(10, 20),
    taintSt' = initTaintState,
  }

  // Parallel ("agg") subsystem transitions.
  action stepAggSub = any {
    nondet idx = 0.to(2 * K - 1).oneOf()
    all {
      Agg::canStartCand(aggSt, idx),
      aggSt' = Agg::startCand(aggSt, idx),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet idx = 0.to(2 * K - 1).oneOf()
    nondet out = OUTCOMES.oneOf()
    nondet tries = Set(0, 1, 2).oneOf()
    all {
      Agg::canStepCand(aggSt, idx),
      aggSt' = Agg::stepCand(aggSt, idx, out, tries),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt,
      taintSt' = buildRefinementEvidence(taintSt, Clean),
    },
    all {
      Agg::canDrainPhaseA(aggSt),
      aggSt' = Agg::drainPhaseA(aggSt),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet idx = 0.to(2 * K - 1).oneOf()
    all {
      Agg::canStartCandRoll(aggSt, idx),
      aggSt' = Agg::startCandRoll(aggSt, idx),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet idx = 0.to(2 * K - 1).oneOf()
    all {
      Agg::canFinishCandRoll(aggSt, idx),
      aggSt' = Agg::finishCandRoll(aggSt, idx),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    all {
      Agg::canDrainPhaseB(aggSt),
      aggSt' = Agg::drainPhaseB(aggSt),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet idx = 0.to(K - 1).oneOf()
    all {
      Agg::canStartAgg(aggSt, idx),
      aggSt' = Agg::startAgg(aggSt, idx),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet idx = 0.to(K - 1).oneOf()
    nondet out = OUTCOMES.oneOf()
    nondet tries = Set(0, 1, 2).oneOf()
    all {
      Agg::canStepAgg(aggSt, idx),
      aggSt' = Agg::stepAgg(aggSt, idx, out, tries),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt,
      taintSt' = buildRefinementEvidence(taintSt, Clean),
    },
    all {
      Agg::canDrainPhaseC(aggSt),
      aggSt' = Agg::drainPhaseC(aggSt),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet idx = 0.to(K - 1).oneOf()
    all {
      Agg::canStartAggRoll(aggSt, idx),
      aggSt' = Agg::startAggRoll(aggSt, idx),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet idx = 0.to(K - 1).oneOf()
    all {
      Agg::canFinishAggRoll(aggSt, idx),
      aggSt' = Agg::finishAggRoll(aggSt, idx),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    all {
      Agg::canDrainPhaseD(aggSt),
      aggSt' = Agg::drainPhaseD(aggSt),
      seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
  }

  // Sequential ("seq") subsystem transitions.
  action stepSeqSub = any {
    nondet out = OUTCOMES.oneOf()
    nondet tries = Set(0, 1, 2).oneOf()
    all {
      Seq::canStepSeqInv(seqSt),
      seqSt' = Seq::stepSeqInv(seqSt, out, tries),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt,
      taintSt' = buildRefinementEvidence(taintSt, Clean),
    },
    nondet out = OUTCOMES.oneOf()
    nondet tries = Set(0, 1, 2).oneOf()
    all {
      Seq::canStepSeqDom(seqSt),
      seqSt' = Seq::stepSeqDom(seqSt, out, tries),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt,
      taintSt' = buildRefinementEvidence(taintSt, Clean),
    },
    all {
      Seq::canDrainSeqPair(seqSt),
      seqSt' = Seq::drainSeqPair(seqSt),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    all {
      Seq::canRollSeqInv(seqSt),
      seqSt' = Seq::rollSeqInv(seqSt),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    all {
      Seq::canRollSeqDom(seqSt),
      seqSt' = Seq::rollSeqDom(seqSt),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    all {
      Seq::canDrainSeqRollPair(seqSt),
      seqSt' = Seq::drainSeqRollPair(seqSt),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet out = OUTCOMES.oneOf()
    nondet tries = Set(0, 1, 2).oneOf()
    all {
      Seq::canStepSeqCompose(seqSt),
      seqSt' = Seq::stepSeqCompose(seqSt, out, tries),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt,
      taintSt' = buildRefinementEvidence(taintSt, Clean),
    },
    all {
      Seq::canDrainSeqCompose(seqSt),
      seqSt' = Seq::drainSeqCompose(seqSt),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    all {
      Seq::canRollSeqCompose(seqSt),
      seqSt' = Seq::rollSeqCompose(seqSt),
      aggSt' = aggSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
  }

  // Schedule, runmark, and taint/judge transitions.
  action stepSchedSub = any {
    nondet d = 1.to(Sched::NUM_DOMAINS).oneOf()
    all {
      Sched::canDomRetain(schedSt, d),
      schedSt' = Sched::stepDomRetain(schedSt, d),
      aggSt' = aggSt, seqSt' = seqSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet d = 1.to(Sched::NUM_DOMAINS).oneOf()
    all {
      Sched::canDomCheckResume(schedSt, d),
      schedSt' = Sched::stepDomCheckResume(schedSt, d),
      aggSt' = aggSt, seqSt' = seqSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet d = 1.to(Sched::NUM_DOMAINS).oneOf()
    nondet basesOk = Set(true, false).oneOf()
    all {
      Sched::canDomRollBases(schedSt, d),
      schedSt' = Sched::stepDomRollBases(schedSt, d, basesOk),
      aggSt' = aggSt, seqSt' = seqSt, slotSt' = slotSt, taintSt' = taintSt,
    },
    nondet d = 1.to(Sched::NUM_DOMAINS).oneOf()
    nondet modeOk = Set(true, false).oneOf()
    nondet selOk = Set(true, false).oneOf()
    nondet hasExp = Set(true, false).oneOf()
    all {
      Sched::canDomRunAgg(schedSt, d),
      schedSt' = Sched::stepDomRunAgg(schedSt, d, modeOk, selOk, hasExp),
      aggSt' = aggSt, seqSt' = seqSt, slotSt' = slotSt,
      taintSt' = runReflectionTaint(buildSelectionEvidence(taintSt, modeOk and selOk), Clean),
    },
    nondet d = 1.to(Sched::NUM_DOMAINS).oneOf()
    nondet modeOk = Set(true, false).oneOf()
    nondet selOk = Set(true, false).oneOf()
    nondet hasExp = Set(true, false).oneOf()
    all {
      Sched::canDomRunSeq(schedSt, d),
      schedSt' = Sched::stepDomRunSeq(schedSt, d, modeOk, selOk, hasExp),
      aggSt' = aggSt, seqSt' = seqSt, slotSt' = slotSt,
      taintSt' = runReflectionTaint(buildSelectionEvidence(taintSt, modeOk and selOk), Clean),
    },
    nondet d = 1.to(Sched::NUM_DOMAINS).oneOf()
    all {
      Sched::canCrashAndRestartDomain(schedSt, d),
      schedSt' = Sched::crashAndRestartDomain(schedSt, d),
      aggSt' = aggSt, seqSt' = seqSt, slotSt' = crashSlotMidRun(slotSt), taintSt' = taintSt,
    },
    nondet d = 1.to(Sched::NUM_DOMAINS).oneOf()
    nondet t = 1.to(Sched::NUM_TASKS).oneOf()
    nondet byInputs = Set(true, false).oneOf()
    all {
      schedSt.crashesUsed < Sched::MAX_CRASHES,
      schedSt' = Sched::tamperCompletedTask(schedSt, d, t, byInputs),
      aggSt' = aggSt, seqSt' = seqSt, slotSt' = slotSt, taintSt' = taintSt,
    },
  }

  action stepRunmarkAndTaint = any {
    all {
      not(slotSt.marker.present) or slotSt.inFlightCrash,
      slotSt' = probeSlotReuse(markSlotComplete(slotSt)),
      aggSt' = aggSt, seqSt' = seqSt, schedSt' = schedSt, taintSt' = taintSt,
    },
    nondet kind = Set(1, 2, 3, 4, 5).oneOf()
    val mutated =
      if (kind == 1) crashSlotMidRun(slotSt)
      else if (kind == 2) tamperSlotHarness(slotSt, slotSt.liveHarnessFp + 1)
      else if (kind == 3) changeSlotInputs(slotSt, slotSt.liveInputsFp + 1)
      else if (kind == 4) deleteSlotArtifact(slotSt)
      else corruptSlotVersion(slotSt, 2)
    all {
      slotSt.marker.present,
      slotSt' = probeSlotReuse(mutated),
      aggSt' = aggSt, seqSt' = seqSt, schedSt' = schedSt, taintSt' = taintSt,
    },
    all {
      not(taintSt.tripwireTripped),
      taintSt' = buildRefinementEvidence(taintSt, Grader),
      aggSt' = aggSt, seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt,
    },
    all {
      canRunJudge(taintSt),
      taintSt' = runPostHocJudge(taintSt),
      aggSt' = aggSt, seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt,
    },
  }

  pure def allSubsystemsTerminal(a: Agg::AggState, s: Seq::SeqState, sc: Sched::ScheduleState): bool =
    a.phase == Agg::AggDone and s.phase == Seq::SeqDone and Sched::allDomainsDone(sc)

  action stepStutterWhenTerminal = all {
    allSubsystemsTerminal(aggSt, seqSt, schedSt),
    aggSt' = aggSt,
    seqSt' = seqSt,
    schedSt' = schedSt,
    slotSt' = slotSt,
    taintSt' = taintSt,
  }

  action step = any {
    stepAggSub,
    stepSeqSub,
    stepSchedSub,
    stepRunmarkAndTaint,
    stepStutterWhenTerminal,
  }

  // Compositional symbolic-verification step actions (for Apalache full-depth reachability
  // of AggDone, SeqDone, and multi-task Schedule/Taint/Runmark without orthogonal interleaving blowup).
  action stepAggVerify = any {
    stepAggSub,
    all {
      aggSt.phase == Agg::AggDone,
      aggSt' = aggSt, seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
  }

  action stepSeqVerify = any {
    stepSeqSub,
    all {
      seqSt.phase == Seq::SeqDone,
      aggSt' = aggSt, seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
  }

  action stepSchedTaintVerify = any {
    stepSchedSub,
    stepRunmarkAndTaint,
    all {
      Sched::allDomainsDone(schedSt),
      aggSt' = aggSt, seqSt' = seqSt, schedSt' = schedSt, slotSt' = slotSt, taintSt' = taintSt,
    },
  }

  // Master invariant suite checked across every reachable state.
  val BudgetIdentityAgg = Agg::aggBudgetIdentityInv(aggSt)
  val LedgerOrderIndependent = Agg::aggLedgerOrderIndependentInv(aggSt)
  val PhaseOrdering = Agg::aggPhaseOrderingInv(aggSt)
  val WidthBoundAgg = Agg::aggWidthBoundInv(aggSt)
  val StagesSoundAgg = Agg::aggStagesSoundInv(aggSt)

  val BudgetIdentitySeq = Seq::seqBudgetIdentityInv(seqSt)
  val CheckpointChain = Seq::seqCheckpointChainInv(seqSt)
  val EvidenceMonotone = Seq::seqEvidenceMonotoneInv(seqSt)
  val StagesSoundSeq = Seq::seqStagesSoundInv(seqSt)

  val ModeIsolation = Sched::modeAndDomainIsolationInv(schedSt)
  val CausalIsolation = Sched::causalIsolationInv(schedSt)
  val StaleSelectionCleared = Sched::staleSelectionClearedInv(schedSt)
  val StatusSound = Sched::statusSoundInv(schedSt)
  val ScheduleResumeSound = Sched::scheduleResumeSoundInv(schedSt)
  val TrivialSelection = Sched::trivialSelectionInv(schedSt)
  val ExperienceGate = Sched::experienceGateInv(schedSt)

  val RunmarkSound = runmarkAllInv(slotSt)
  val AnswerFree = answerFreeAllInv(taintSt)

  val NoDeadlock =
    allSubsystemsTerminal(aggSt, seqSt, schedSt)
      or (aggSt.phase != Agg::AggDone)
      or (seqSt.phase != Seq::SeqDone)
      or not(Sched::allDomainsDone(schedSt))

  val AllInvariants =
    BudgetIdentityAgg
      and LedgerOrderIndependent
      and PhaseOrdering
      and WidthBoundAgg
      and StagesSoundAgg
      and BudgetIdentitySeq
      and CheckpointChain
      and EvidenceMonotone
      and StagesSoundSeq
      and ModeIsolation
      and CausalIsolation
      and StaleSelectionCleared
      and StatusSound
      and ScheduleResumeSound
      and TrivialSelection
      and ExperienceGate
      and RunmarkSound
      and AnswerFree
      and NoDeadlock
}

module harness2_k1 {
  import harness2(K = 1).*
}

module harness2_k2 {
  import harness2(K = 2).*
}

module harness2_k3 {
  import harness2(K = 3).*
}
