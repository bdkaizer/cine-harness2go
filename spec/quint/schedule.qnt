// -*- mode: Bluespec; -*-
// Multi-domain sweep, per-mode Library causal/mode isolation, incremental summary
// checkpointing, stale-selection clearing, crash/resume, and trivial k=1 selection (schedule.py).
module schedule {
  import types.* from "./types"

  const K: int

  pure val NUM_DOMAINS: int = 2
  pure val NUM_TASKS: int = 3
  pure val MAX_CRASHES: int = 2

  type LibEntry = {
    originDom: int,
    originMode: Mode,
    originTask: int,
  }

  type TaskSummary = {
    status: TaskStatus,
    recordedInputsFp: int,
    liveInputsFp: int,
    aggModeOk: bool,
    seqModeOk: bool,
    aggSel: SelectionRecord,
    seqSel: SelectionRecord,
    aggLiveHarnessFp: int,
    seqLiveHarnessFp: int,
    aggArtifactOk: bool,
    seqArtifactOk: bool,
    wasSkippedOnResume: bool,
  }

  type DomStep =
    | DomStepRetain
    | DomStepCheckResume
    | DomStepRollBases
    | DomStepRunAgg
    | DomStepRunSeq
    | DomStepDone

  type ScheduleState = {
    domCursor: int -> int,              // domain -> current task index (1..NUM_TASKS+1)
    domStep: int -> DomStep,            // domain -> lifecycle sub-step
    libAgg: int -> Set[LibEntry],       // library/agg/<domain>
    libSeq: int -> Set[LibEntry],       // library/seq/<domain>
    observedAggLib: int -> Set[LibEntry], // snapshot observed by active agg run in domain
    observedSeqLib: int -> Set[LibEntry], // snapshot observed by active seq run in domain
    observedTask: int -> int,           // task index corresponding to observed*Lib
    summaries: int -> (int -> TaskSummary),
    crashesUsed: int,
  }

  pure def emptySelection(defaultLabel: Label): SelectionRecord = {
    ok: false,
    fallback: false,
    trivial: false,
    chosenLabel: defaultLabel,
    chosenTreeFp: -1,
    hasExperience: false,
  }

  pure def initTaskSummary(t: int): TaskSummary = {
    status: StPending,
    recordedInputsFp: 100 + t,
    liveInputsFp: 100 + t,
    aggModeOk: false,
    seqModeOk: false,
    aggSel: emptySelection(LAgg(1)),
    seqSel: emptySelection(LC(1)),
    aggLiveHarnessFp: -1,
    seqLiveHarnessFp: -1,
    aggArtifactOk: false,
    seqArtifactOk: false,
    wasSkippedOnResume: false,
  }

  pure def initScheduleState: ScheduleState = {
    domCursor: 1.to(NUM_DOMAINS).mapBy(_ => 1),
    domStep: 1.to(NUM_DOMAINS).mapBy(_ => DomStepRetain),
    libAgg: 1.to(NUM_DOMAINS).mapBy(_ => Set()),
    libSeq: 1.to(NUM_DOMAINS).mapBy(_ => Set()),
    observedAggLib: 1.to(NUM_DOMAINS).mapBy(_ => Set()),
    observedSeqLib: 1.to(NUM_DOMAINS).mapBy(_ => Set()),
    observedTask: 1.to(NUM_DOMAINS).mapBy(_ => 1),
    summaries: 1.to(NUM_DOMAINS).mapBy(_ => 1.to(NUM_TASKS).mapBy(t => initTaskSummary(t))),
    crashesUsed: 0,
  }

  // Causal prefix pruning: lib.retain(task_ids[:i-1]) in schedule.py:769.
  pure def retainCausalPrefix(entries: Set[LibEntry], currentTask: int): Set[LibEntry] =
    entries.filter(e => e.originTask < currentTask)

  // Resume predicate matching schedule.py:_resume (both agg and seq requested).
  pure def canResumeTask(sum: TaskSummary): bool =
    (sum.status == StOk or sum.status == StPartial)
      and sum.recordedInputsFp == sum.liveInputsFp
      and sum.aggModeOk and sum.aggSel.ok
      and sum.seqModeOk and sum.seqSel.ok
      and sum.aggArtifactOk and sum.seqArtifactOk
      and sum.aggSel.chosenTreeFp >= 0
      and sum.aggSel.chosenTreeFp == sum.aggLiveHarnessFp
      and sum.seqSel.chosenTreeFp >= 0
      and sum.seqSel.chosenTreeFp == sum.seqLiveHarnessFp

  pure def mergedStatus(sum: TaskSummary): TaskStatus =
    if (sum.aggModeOk and sum.aggSel.ok and sum.seqModeOk and sum.seqSel.ok) StOk else StPartial

  // Step 1: Retain causal prefix before inspecting/running task t in domain d.
  pure def canDomRetain(st: ScheduleState, d: int): bool =
    d >= 1 and d <= NUM_DOMAINS
      and st.domCursor.get(d) <= NUM_TASKS
      and st.domStep.get(d) == DomStepRetain

  pure def stepDomRetain(st: ScheduleState, d: int): ScheduleState =
    val t = st.domCursor.get(d)
    {
      ...st,
      libAgg: st.libAgg.set(d, retainCausalPrefix(st.libAgg.get(d), t)),
      libSeq: st.libSeq.set(d, retainCausalPrefix(st.libSeq.get(d), t)),
      domStep: st.domStep.set(d, DomStepCheckResume),
    }

  // Step 2: Check resume; either skip (replaying adopted library entries iff hasExperience) or roll bases.
  pure def canDomCheckResume(st: ScheduleState, d: int): bool =
    d >= 1 and d <= NUM_DOMAINS
      and st.domCursor.get(d) <= NUM_TASKS
      and st.domStep.get(d) == DomStepCheckResume

  pure def stepDomCheckResume(st: ScheduleState, d: int): ScheduleState =
    val t = st.domCursor.get(d)
    val domSums = st.summaries.get(d)
    val sum = domSums.get(t)
    if (canResumeTask(sum)) {
      val nextAggLib =
        if (sum.aggSel.hasExperience)
          st.libAgg.get(d).union(Set({ originDom: d, originMode: ModeAgg, originTask: t }))
        else
          st.libAgg.get(d)
      val nextSeqLib =
        if (sum.seqSel.hasExperience)
          st.libSeq.get(d).union(Set({ originDom: d, originMode: ModeSeq, originTask: t }))
        else
          st.libSeq.get(d)
      val nextCursor = t + 1
      val nextStep = if (nextCursor > NUM_TASKS) DomStepDone else DomStepRetain
      val skippedSum = { ...sum, wasSkippedOnResume: true }
      {
        ...st,
        libAgg: st.libAgg.set(d, nextAggLib),
        libSeq: st.libSeq.set(d, nextSeqLib),
        summaries: st.summaries.set(d, domSums.set(t, skippedSum)),
        domCursor: st.domCursor.set(d, nextCursor),
        domStep: st.domStep.set(d, nextStep),
      }
    } else {
      // Starting fresh execution: snapshot inputs fingerprint.
      val resetSum = { ...sum, recordedInputsFp: sum.liveInputsFp, wasSkippedOnResume: false }
      {
        ...st,
        summaries: st.summaries.set(d, domSums.set(t, resetSum)),
        domStep: st.domStep.set(d, DomStepRollBases),
      }
    }

  // Step 3: Shared base rollouts; if all bases fail, status becomes base-failed and stale selections clear.
  pure def canDomRollBases(st: ScheduleState, d: int): bool =
    d >= 1 and d <= NUM_DOMAINS
      and st.domCursor.get(d) <= NUM_TASKS
      and st.domStep.get(d) == DomStepRollBases

  pure def stepDomRollBases(st: ScheduleState, d: int, basesSucceeded: bool): ScheduleState =
    val t = st.domCursor.get(d)
    val domSums = st.summaries.get(d)
    val sum = domSums.get(t)
    if (basesSucceeded) {
      {
        ...st,
        observedTask: st.observedTask.set(d, t),
        observedAggLib: st.observedAggLib.set(d, st.libAgg.get(d)),
        domStep: st.domStep.set(d, DomStepRunAgg),
      }
    } else {
      val failedSum = {
        ...sum,
        status: StBaseFailed,
        aggModeOk: false,
        seqModeOk: false,
        aggSel: emptySelection(LAgg(1)),
        seqSel: emptySelection(LC(1)),
      }
      val nextCursor = t + 1
      val nextStep = if (nextCursor > NUM_TASKS) DomStepDone else DomStepRetain
      {
        ...st,
        summaries: st.summaries.set(d, domSums.set(t, failedSum)),
        domCursor: st.domCursor.set(d, nextCursor),
        domStep: st.domStep.set(d, nextStep),
      }
    }

  // Step 4: Run "agg" mode + selection + reflection + incremental partial summary checkpoint.
  pure def canDomRunAgg(st: ScheduleState, d: int): bool =
    d >= 1 and d <= NUM_DOMAINS
      and st.domCursor.get(d) <= NUM_TASKS
      and st.domStep.get(d) == DomStepRunAgg

  pure def stepDomRunAgg(
    st: ScheduleState,
    d: int,
    modeSucceeded: bool,
    selSucceeded: bool,
    hasExp: bool
  ): ScheduleState =
    val t = st.domCursor.get(d)
    val domSums = st.summaries.get(d)
    val sum = domSums.get(t)
    if (modeSucceeded and selSucceeded) {
      val fp = 1000 + d * 10 + t
      val selRec: SelectionRecord = {
        ok: true,
        fallback: false,
        trivial: (K == 1),
        chosenLabel: LAgg(1),
        chosenTreeFp: fp,
        hasExperience: hasExp,
      }
      val updatedSum = {
        ...sum,
        status: StPartial,
        aggModeOk: true,
        aggSel: selRec,
        aggLiveHarnessFp: fp,
        aggArtifactOk: true,
      }
      val nextLib =
        if (hasExp)
          st.libAgg.get(d).union(Set({ originDom: d, originMode: ModeAgg, originTask: t }))
        else
          st.libAgg.get(d)
      {
        ...st,
        libAgg: st.libAgg.set(d, nextLib),
        summaries: st.summaries.set(d, domSums.set(t, updatedSum)),
        observedSeqLib: st.observedSeqLib.set(d, st.libSeq.get(d)),
        domStep: st.domStep.set(d, DomStepRunSeq),
      }
    } else {
      // Failure clears stale selection for agg mode (fix #82).
      val clearedSum = {
        ...sum,
        status: StPartial,
        aggModeOk: modeSucceeded,
        aggSel: { ...emptySelection(LAgg(1)), fallback: (modeSucceeded and not(selSucceeded)) },
        aggArtifactOk: false,
      }
      {
        ...st,
        summaries: st.summaries.set(d, domSums.set(t, clearedSum)),
        observedSeqLib: st.observedSeqLib.set(d, st.libSeq.get(d)),
        domStep: st.domStep.set(d, DomStepRunSeq),
      }
    }

  // Step 5: Run "seq" mode + selection + reflection + final merged summary write.
  pure def canDomRunSeq(st: ScheduleState, d: int): bool =
    d >= 1 and d <= NUM_DOMAINS
      and st.domCursor.get(d) <= NUM_TASKS
      and st.domStep.get(d) == DomStepRunSeq

  pure def stepDomRunSeq(
    st: ScheduleState,
    d: int,
    modeSucceeded: bool,
    selSucceeded: bool,
    hasExp: bool
  ): ScheduleState =
    val t = st.domCursor.get(d)
    val domSums = st.summaries.get(d)
    val sum = domSums.get(t)
    val nextCursor = t + 1
    val nextStep = if (nextCursor > NUM_TASKS) DomStepDone else DomStepRetain
    if (modeSucceeded and selSucceeded) {
      val fp = 2000 + d * 10 + t
      val selRec: SelectionRecord = {
        ok: true,
        fallback: false,
        trivial: (K == 1),
        chosenLabel: LC(K),
        chosenTreeFp: fp,
        hasExperience: hasExp,
      }
      val preMerge = {
        ...sum,
        seqModeOk: true,
        seqSel: selRec,
        seqLiveHarnessFp: fp,
        seqArtifactOk: true,
      }
      val finalSum = { ...preMerge, status: mergedStatus(preMerge) }
      val nextLib =
        if (hasExp)
          st.libSeq.get(d).union(Set({ originDom: d, originMode: ModeSeq, originTask: t }))
        else
          st.libSeq.get(d)
      {
        ...st,
        libSeq: st.libSeq.set(d, nextLib),
        summaries: st.summaries.set(d, domSums.set(t, finalSum)),
        domCursor: st.domCursor.set(d, nextCursor),
        domStep: st.domStep.set(d, nextStep),
      }
    } else {
      val preMerge = {
        ...sum,
        seqModeOk: modeSucceeded,
        seqSel: { ...emptySelection(LC(K)), fallback: (modeSucceeded and not(selSucceeded)) },
        seqArtifactOk: false,
      }
      val finalSum = { ...preMerge, status: mergedStatus(preMerge) }
      {
        ...st,
        summaries: st.summaries.set(d, domSums.set(t, finalSum)),
        domCursor: st.domCursor.set(d, nextCursor),
        domStep: st.domStep.set(d, nextStep),
      }
    }

  // Nondeterministic crash + domain restart (tests resume soundness, partial checkpointing, and causal retain).
  pure def canCrashAndRestartDomain(st: ScheduleState, d: int): bool =
    d >= 1 and d <= NUM_DOMAINS and st.crashesUsed < MAX_CRASHES

  pure def crashAndRestartDomain(st: ScheduleState, d: int): ScheduleState = {
    ...st,
    domCursor: st.domCursor.set(d, 1),
    domStep: st.domStep.set(d, DomStepRetain),
    observedTask: st.observedTask.set(d, 1),
    observedAggLib: st.observedAggLib.set(d, Set()),
    observedSeqLib: st.observedSeqLib.set(d, Set()),
    crashesUsed: st.crashesUsed + 1,
  }

  // Tamper action on a task between runs (edit chosen harness or change task inputs).
  pure def tamperCompletedTask(st: ScheduleState, d: int, t: int, tamperInputs: bool): ScheduleState =
    val domSums = st.summaries.get(d)
    val sum = domSums.get(t)
    val tampered =
      if (tamperInputs)
        { ...sum, liveInputsFp: sum.liveInputsFp + 999, wasSkippedOnResume: false }
      else
        { ...sum, aggLiveHarnessFp: sum.aggLiveHarnessFp + 999, wasSkippedOnResume: false }
    {
      ...st,
      summaries: st.summaries.set(d, domSums.set(t, tampered)),
    }

  pure def allDomainsDone(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d => st.domStep.get(d) == DomStepDone)

  // Schedule invariants.

  // 1. Mode & domain isolation: library/agg/<d> only ever holds (d, ModeAgg, *) entries;
  //    library/seq/<d> only ever holds (d, ModeSeq, *) entries.
  pure def modeAndDomainIsolationInv(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d =>
      st.libAgg.get(d).forall(e => e.originDom == d and e.originMode == ModeAgg)
        and st.libSeq.get(d).forall(e => e.originDom == d and e.originMode == ModeSeq)
    )

  // 2. Causal isolation: whenever task t in domain d observes a library in mode m,
  //    every entry comes strictly from an earlier task t' < t in the same domain and mode.
  pure def causalIsolationInv(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d =>
      val tObs = st.observedTask.get(d)
      st.observedAggLib.get(d).forall(e =>
        e.originDom == d and e.originMode == ModeAgg and e.originTask < tObs
      )
      and
      st.observedSeqLib.get(d).forall(e =>
        e.originDom == d and e.originMode == ModeSeq and e.originTask < tObs
      )
    )

  // 3. Stale selection clearing: an unsuccessful mode or base-failed task never retains sel.ok == true.
  pure def staleSelectionClearedInv(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d =>
      1.to(NUM_TASKS).forall(t =>
        val sum = st.summaries.get(d).get(t)
        (not(sum.aggModeOk) implies not(sum.aggSel.ok))
          and (not(sum.seqModeOk) implies not(sum.seqSel.ok))
          and ((sum.status == StBaseFailed) implies (not(sum.aggSel.ok) and not(sum.seqSel.ok)))
      )
    )

  // 4. Summary status soundness: status == StOk iff both requested modes and their selections succeeded.
  pure def statusSoundInv(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d =>
      1.to(NUM_TASKS).forall(t =>
        val sum = st.summaries.get(d).get(t)
        (sum.status == StOk) implies (
          sum.aggModeOk and sum.aggSel.ok and sum.seqModeOk and sum.seqSel.ok
        )
      )
    )

  // 5. Resume soundness: a task skipped on resume must satisfy all fingerprint & artifact checks.
  pure def scheduleResumeSoundInv(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d =>
      1.to(NUM_TASKS).forall(t =>
        val sum = st.summaries.get(d).get(t)
        sum.wasSkippedOnResume implies canResumeTask(sum)
      )
    )

  // 6. Trivial selection at k=1: ok selections have trivial == (K == 1).
  pure def trivialSelectionInv(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d =>
      1.to(NUM_TASKS).forall(t =>
        val sum = st.summaries.get(d).get(t)
        (sum.aggSel.ok implies (sum.aggSel.trivial == (K == 1)))
          and (sum.seqSel.ok implies (sum.seqSel.trivial == (K == 1)))
      )
    )

  // 7. Experience gate: NO_ENTRY (hasExperience == false) never enters Library.
  pure def experienceGateInv(st: ScheduleState): bool =
    1.to(NUM_DOMAINS).forall(d =>
      st.libAgg.get(d).forall(e =>
        st.summaries.get(d).get(e.originTask).aggSel.ok
          and st.summaries.get(d).get(e.originTask).aggSel.hasExperience
      )
      and
      st.libSeq.get(d).forall(e =>
        st.summaries.get(d).get(e.originTask).seqSel.ok
          and st.summaries.get(d).get(e.originTask).seqSel.hasExperience
      )
    )

  pure def scheduleAllInv(st: ScheduleState): bool =
    modeAndDomainIsolationInv(st)
      and causalIsolationInv(st)
      and staleSelectionClearedInv(st)
      and statusSoundInv(st)
      and scheduleResumeSoundInv(st)
      and trivialSelectionInv(st)
      and experienceGateInv(st)
}
