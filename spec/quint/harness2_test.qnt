// -*- mode: Bluespec; -*-
// Scenario unit tests verifying key Harness² state transitions and edge cases.
module harness2_test {
  import types.* from "./types"
  import ledger.* from "./ledger"
  import stage.* from "./stage"
  import runmark.* from "./runmark"
  import answer_free.* from "./answer_free"
  import broker.* from "./broker"
  import recursion_agg(K = 2) as Agg2 from "./recursion_agg"
  import recursion_seq(K = 2) as Seq2 from "./recursion_seq"
  import schedule(K = 1) as Sched1 from "./schedule"
  import schedule(K = 2) as Sched2 from "./schedule"

  // 1. Canonical ledger definitions satisfy R=4k, P=3k, and NoDup for k in 1..4.
  run identityDefMatchesSpecTest = {
    assert(1.to(4).forall(k =>
      val baseLed = canonicalAggRollouts(k).foldl(emptyLedger, (acc, l) => appendRollout(acc, l))
      val fullAgg = canonicalAggSessions(k).foldl(baseLed, (acc, l) => appendSession(acc, l, 1))
      val baseSeq = canonicalSeqRollouts(k).foldl(emptyLedger, (acc, l) => appendRollout(acc, l))
      val fullSeq = canonicalSeqSessions(k).foldl(baseSeq, (acc, l) => appendSession(acc, l, 2))
      assertIdentity(fullAgg, k)
        and assertIdentity(fullSeq, k)
        and sessionAttemptTotal(fullSeq) == 2 * expectedSessions(k)
    ))
  }

  // 2. Rejected attempt 1 edits are preserved in context/harness/ for attempt 2 (#33),
  //    and attempt 2 validation recovery succeeds without fallback.
  run invalidProposalRetriesWithRejectedEditsTest = {
    val s0 = initStage(LInv(1), 0)
    val s1 = stepStage(s0, OutInvalid(77), 1)
    val s2 = stepStage(s1, OutValid(88), 2)
    assert(s1.phase == StageAttempt2)
      and assert(s1.workingTree == 77)
      and assert(s2.phase == StageDone)
      and assert(s2.attempt2Input == 77)
      and assert(not(s2.fellBack))
      and assert(s2.resultTree == 88)
      and assert(s2.stageAttempts == 2)
      and assert(s2.totalTransportCalls == 3)
      and assert(stageAllInv(s2))
  }

  // 3. Two consecutive invalid attempts deterministically inherit fallback without marking executionFailed.
  run invalidTwiceInheritsFallbackTest = {
    val s0 = initStage(LDom(1), 5)
    val s1 = stepStage(s0, OutOffSurface(42), 1)
    val s2 = stepStage(s1, OutEmpty, 1)
    assert(s2.phase == StageDone)
      and assert(s2.fellBack)
      and assert(not(s2.executionFailed))
      and assert(s2.resultTree == 5)
      and assert(stageAllInv(s2))
  }

  // 4. Transport exhaustion breaks immediately on attempt 1 and sets executionFailed (#110).
  run transportFailureAbortsStageAndMarksFailedTest = {
    val s0 = initStage(LAgg(1), 0)
    val s1 = stepStage(s0, OutTransportFail, 2)
    assert(s1.phase == StageDone)
      and assert(s1.stageAttempts == 1)
      and assert(s1.fellBack)
      and assert(s1.executionFailed)
      and assert(s1.resultTree == 0)
      and assert(stageAllInv(s1))
  }

  // 5. Out-of-order width-2 completion in agg k=2 produces identical canonical ledger order (R=8, P=6).
  run aggOutOfOrderCompletionCanonicalLedgerTest = {
    val a0 = Agg2::initAggState
    val a1 = Agg2::startCand(Agg2::startCand(a0, 0), 1)
    val a2 = Agg2::stepCand(a1, 1, OutValid(101), 1)
    val a3 = Agg2::startCand(a2, 2)
    val a4 = Agg2::stepCand(a3, 0, OutValid(100), 1)
    val a5 = Agg2::startCand(a4, 3)
    val a6 = Agg2::stepCand(Agg2::stepCand(a5, 3, OutValid(103), 1), 2, OutKeptBase, 1)
    val a7 = Agg2::drainPhaseA(a6)
    val b1 = Agg2::finishCandRoll(Agg2::startCandRoll(Agg2::startCandRoll(a7, 0), 1), 1)
    val b2 = Agg2::finishCandRoll(Agg2::startCandRoll(b1, 2), 0)
    val b3 = Agg2::finishCandRoll(Agg2::finishCandRoll(Agg2::startCandRoll(b2, 3), 3), 2)
    val b4 = Agg2::drainPhaseB(b3)
    val c1 = Agg2::startAgg(Agg2::startAgg(b4, 0), 1)
    val c2 = Agg2::stepAgg(Agg2::stepAgg(c1, 1, OutValid(201), 1), 0, OutValid(200), 1)
    val c3 = Agg2::drainPhaseC(c2)
    val d1 = Agg2::finishAggRoll(Agg2::startAggRoll(Agg2::startAggRoll(c3, 0), 1), 1)
    val d2 = Agg2::finishAggRoll(d1, 0)
    val doneSt = Agg2::drainPhaseD(d2)
    assert(doneSt.phase == Agg2::AggDone)
      and assert(doneSt.modeOk)
      and assert(Agg2::aggAllInv(doneSt))
  }

  // 6. Sequential k=2 checkpoint chain: round 2 inherits c1's tree (301) and falls back to 301 on failure.
  run seqCheckpointChainAndFallbackTest = {
    val s0 = Seq2::initSeqState
    val s1 = Seq2::drainSeqPair(Seq2::stepSeqInv(Seq2::stepSeqDom(s0, OutValid(202), 1), OutValid(201), 1))
    val s2 = Seq2::drainSeqRollPair(Seq2::rollSeqInv(Seq2::rollSeqDom(s1)))
    val s3 = Seq2::rollSeqCompose(Seq2::drainSeqCompose(Seq2::stepSeqCompose(s2, OutValid(301), 1)))
    // Round 2 starts with fallback == 301; let c2 fail twice -> falls back to 301 (not 0!).
    val r1 = Seq2::drainSeqPair(Seq2::stepSeqDom(Seq2::stepSeqInv(s3, OutValid(401), 1), OutKeptBase, 1))
    val r2 = Seq2::drainSeqRollPair(Seq2::rollSeqDom(Seq2::rollSeqInv(r1)))
    val r3 = Seq2::stepSeqCompose(Seq2::stepSeqCompose(r2, OutInvalid(999), 1), OutEmpty, 1)
    val doneSt = Seq2::rollSeqCompose(Seq2::drainSeqCompose(r3))
    assert(doneSt.phase == Seq2::SeqDone)
      and assert(doneSt.modeOk)
      and assert(doneSt.currentCheckpoint == 301)
      and assert(Seq2::seqAllInv(doneSt))
  }

  // 7. Schedule k=1 trivial selection, NO_ENTRY filtering, causal prefix on crash/resume, and tamper re-run.
  run scheduleLifecycleResumeAndTamperTest = {
    val st0 = Sched1::initScheduleState
    // Task 1: agg has experience (true), seq has NO_ENTRY (false).
    val st1 = Sched1::stepDomRollBases(Sched1::stepDomCheckResume(Sched1::stepDomRetain(st0, 1), 1), 1, true)
    val st2 = Sched1::stepDomRunAgg(st1, 1, true, true, true)
    val st3 = Sched1::stepDomRunSeq(st2, 1, true, true, false)
    // Task 2 starts: sees {task 1} in agg library, {} in seq library!
    val st4 = Sched1::stepDomRollBases(Sched1::stepDomCheckResume(Sched1::stepDomRetain(st3, 1), 1), 1, true)
    // Crash mid-task-2 and restart domain 1: task 1 must skip on resume, task 2 runs fresh.
    val crashed = Sched1::crashAndRestartDomain(st4, 1)
    val res1 = Sched1::stepDomCheckResume(Sched1::stepDomRetain(crashed, 1), 1)
    // Tamper task 1 harness and restart again -> task 1 must NOT skip!
    val tampered = Sched1::crashAndRestartDomain(Sched1::tamperCompletedTask(res1, 1, 1, false), 1)
    val resTampered = Sched1::stepDomCheckResume(Sched1::stepDomRetain(tampered, 1), 1)
    assert(st3.summaries.get(1).get(1).aggSel.trivial)
      and assert(st4.observedAggLib.get(1).size() == 1)
      and assert(st4.observedSeqLib.get(1).size() == 0)
      and assert(res1.summaries.get(1).get(1).wasSkippedOnResume)
      and assert(res1.domCursor.get(1) == 2)
      and assert(not(resTampered.summaries.get(1).get(1).wasSkippedOnResume))
      and assert(resTampered.domStep.get(1) == Sched1::DomStepRollBases)
      and assert(Sched1::scheduleAllInv(resTampered))
  }

  // 8. Failed re-run clears stale selection (#82), and failed selection blocks post-hoc judging.
  run staleSelectionClearedAndNeverJudgedTest = {
    val st0 = Sched2::initScheduleState
    val st1 = Sched2::stepDomRunSeq(
      Sched2::stepDomRunAgg(
        Sched2::stepDomRollBases(Sched2::stepDomCheckResume(Sched2::stepDomRetain(st0, 1), 1), 1, true),
        1, true, true, true
      ),
      1, true, true, true
    )
    // Tamper task 1 so it re-runs, then fail agg mode on re-run -> aggSel.ok must clear to false!
    val st2 = Sched2::tamperCompletedTask(Sched2::crashAndRestartDomain(st1, 1), 1, 1, true)
    val st3 = Sched2::stepDomRunAgg(
      Sched2::stepDomRollBases(Sched2::stepDomCheckResume(Sched2::stepDomRetain(st2, 1), 1), 1, true),
      1, false, false, false
    )
    val tsFailed = buildSelectionEvidence(initTaintState, false)
    val tsAfterJudgeAttempt = runPostHocJudge(tsFailed)
    assert(not(st3.summaries.get(1).get(1).aggSel.ok))
      and assert(Sched2::scheduleAllInv(st3))
      and assert(not(hasCurrentGrade(tsAfterJudgeAttempt)))
      and assert(answerFreeAllInv(tsAfterJudgeAttempt))
  }

  // 9. Runmark tamper & partial-crash rejection.
  run runmarkTamperAndPartialCrashTest = {
    val r0 = initRunSlot(10, 20)
    val r1 = probeSlotReuse(markSlotComplete(r0))
    val rCrash = probeSlotReuse(crashSlotMidRun(r1))
    val rTamper = probeSlotReuse(tamperSlotHarness(r1, 99))
    val rInputs = probeSlotReuse(changeSlotInputs(r1, 99))
    val rDel = probeSlotReuse(deleteSlotArtifact(r1))
    val rVer = probeSlotReuse(corruptSlotVersion(r1, 2))
    assert(r1.lastReuseDecision)
      and assert(not(rCrash.lastReuseDecision))
      and assert(not(rTamper.lastReuseDecision))
      and assert(not(rInputs.lastReuseDecision))
      and assert(not(rDel.lastReuseDecision))
      and assert(not(rVer.lastReuseDecision))
      and assert(runmarkAllInv(r1))
  }

  // 10. Broker: verdicts never reach tainted roles, delivery implies logging, and
  //     a full inbox rejects further sends (back-pressure) without logging.
  run brokerTaintLoggingAndBackpressureTest = {
    val s0 = initBroker(AGENTS)
    val s1 = send(s0, "orch", "w1", KVerdict)
    val s2 = send(s1, "judge", "w1", KVerdict)
    val s3 = send(s2, "orch", "lib", KVerdict)
    val s4 = send(s3, "judge", "orch", KVerdict)
    val s5 = send(send(s4, "orch", "w1", KTask), "orch", "w1", KControl)
    val s6 = send(s5, "orch", "w1", KTask)
    val s7 = send(drain(s6, "w1"), "orch", "w1", KTask)
    assert(s3.logged.size() == 0)
      and assert(s4.delivered.size() == 1)
      and assert(s6 == s5)
      and assert(s7.seq == 4)
      and assert(noVerdictToTainted(s7))
      and assert(everyDeliveredLogged(s7))
      and assert(queuesBounded(s7))
  }

  // 11. Mailbox leases: exclusive claim, activity-gated renewal keeps ownership,
  //     stalled or wall-capped workers stop renewing and reap cleanly, coordinator
  //     cancel revokes immediately, and journal ingest is idempotent.
  run mailboxLeaseAndIngestTest = {
    val l0 = initLeases(TASKS, 3, 1, 5)
    val l1 = claim(l0, "t1", "n1")
    val l2 = claim(l1, "t1", "n2")
    // Within stallWindow=1: renew succeeds at now=1 (expires=4).
    val l3 = renew(tick(l2), "t1", "n1")
    // Without touchActivity, at now=2 (now - lastActivity == 2 > stallWindow): renew is blocked!
    val lStalled = tick(l3)
    val lNoZombie = renew(lStalled, "t1", "n1")
    // Watchdog reaps stalled holder immediately so n2 reclaims without waiting until expires=4.
    val lReaped = reapStalled(lNoZombie, "t1", "n1")
    val l4 = claim(lReaped, "t1", "n2")
    // Active worker touches and renews, then hits maxWall=5 from acquired=2 (at now=7).
    val l5 = renew(touchActivity(tick(tick(l4)), "t1", "n2"), "t1", "n2")
    val l6 = touchActivity(tick(tick(tick(l5))), "t1", "n2")
    val lWallBlocked = renew(l6, "t1", "n2")
    // Coordinator cancel on t2 revokes immediately and makes t2 reclaimable.
    val c1 = cancelLease(claim(lWallBlocked, "t2", "n1"), "t2")
    val c2 = claim(c1, "t2", "n2")
    val j = [{ seq: 1, src: "orch", dst: "w1", kind: KTask }, { seq: 2, src: "w1", dst: "orch", kind: KPatch }]
    assert(l2.leases.get("t1").holder == "n1")
      and assert(l3.leases.get("t1").expires == 4)
      and assert(lNoZombie == lStalled)
      and assert(l4.leases.get("t1").holder == "n2")
      and assert(lWallBlocked == l6)
      and assert(not(live(c1.leases.get("t2"), c1.now)))
      and assert(c2.leases.get("t2").holder == "n2")
      and assert(atMostOneLeaseHolder(c2))
      and assert(noZombieRenewal(c2))
      and assert(ingestIdempotent(Set(), j))
      and assert(ingest(Set(), j).size() == 2)
  }
}
