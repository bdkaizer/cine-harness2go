// -*- mode: Bluespec; -*-
// Information-flow / taint model proving the answer-free boundary across refinement,
// selection, reflection, and post-selection judging (context.py, selection.py, judge.py).
module answer_free {
  import types.* from "./types"

  pure def joinTaint(a: Taint, b: Taint): Taint =
    if (a == Grader or b == Grader) Grader else Clean

  type TaintState = {
    // Ground-truth rubric/eval directory carries Grader taint; stripped task files carry Clean.
    rawDatasetHasRubric: Taint,
    stagedSourceTaint: Taint,        // After copy_source minus leak_globs
    rolloutEvidenceTaint: Taint,     // Trajectories and deliverables from solver rollouts
    libraryTaint: Taint,             // Experience library entries
    refinementContextTaint: Taint,   // context/<stage>/
    selectionContextTaint: Taint,    // selection/<mode><k>/
    reflectionContextTaint: Taint,   // reflection/<mode><k>/
    selectionGen: int,               // Monotonic selection generation (selected_at / run_id)
    selectionDone: bool,
    selectionOk: bool,
    judgedGen: int,                  // Generation of the currently valid grade (0 if ungraded/invalidated)
    judgedScoreTaint: Taint,         // Output written to judged.json
    scoresReadByRefinement: bool,    // Shadow flag: must ALWAYS remain false
    tripwireTripped: bool,           // assert_no_grader_verdicts guard
  }

  pure def initTaintState: TaintState = {
    rawDatasetHasRubric: Grader,
    stagedSourceTaint: Clean,
    rolloutEvidenceTaint: Clean,
    libraryTaint: Clean,
    refinementContextTaint: Clean,
    selectionContextTaint: Clean,
    reflectionContextTaint: Clean,
    selectionGen: 0,
    selectionDone: false,
    selectionOk: false,
    judgedGen: 0,
    judgedScoreTaint: Clean,
    scoresReadByRefinement: false,
    tripwireTripped: false,
  }

  pure def assertClean(t: Taint): bool = (t == Clean)

  // Build refinement stage evidence: combines staged source (leak_globs stripped), rollouts, and library.
  // Never reads judgedScoreTaint or rawDatasetHasRubric; rejects via tripwire if tainted.
  pure def buildRefinementEvidence(ts: TaintState, candidateProposalTaint: Taint): TaintState =
    val combined = joinTaint(ts.stagedSourceTaint, joinTaint(ts.rolloutEvidenceTaint, ts.libraryTaint))
    if (not(assertClean(combined)) or not(assertClean(candidateProposalTaint))) {
      { ...ts, tripwireTripped: true }
    } else {
      { ...ts, refinementContextTaint: combined }
    }

  // Build blind selection evidence: advances selectionGen (invalidating any grade from an older
  // selection generation, matching cli/judge.py:67-87 & fix #45!).
  pure def buildSelectionEvidence(ts: TaintState, selSucceeded: bool): TaintState =
    val selEv = joinTaint(ts.stagedSourceTaint, ts.rolloutEvidenceTaint)
    if (not(assertClean(selEv))) {
      { ...ts, tripwireTripped: true }
    } else {
      val nextGen = ts.selectionGen + 1
      {
        ...ts,
        selectionContextTaint: selEv,
        selectionGen: nextGen,
        selectionDone: true,
        selectionOk: selSucceeded,
      }
    }

  // Build reflection evidence and admit experience into Library only if Clean and sel.ok.
  pure def runReflectionTaint(ts: TaintState, distilledTaint: Taint): TaintState =
    if (not(ts.selectionDone) or not(ts.selectionOk)) {
      ts
    } else {
      val reflEv = joinTaint(ts.refinementContextTaint, ts.selectionContextTaint)
      if (not(assertClean(reflEv)) or not(assertClean(distilledTaint))) {
        { ...ts, tripwireTripped: true }
      } else {
        {
          ...ts,
          reflectionContextTaint: reflEv,
          libraryTaint: joinTaint(ts.libraryTaint, distilledTaint),
        }
      }
    }

  // Post-hoc judging (charness2go judge): strictly gated on persisted ok selection for current generation.
  pure def canRunJudge(ts: TaintState): bool =
    ts.selectionDone and ts.selectionOk and (ts.judgedGen != ts.selectionGen)

  pure def hasCurrentGrade(ts: TaintState): bool =
    ts.selectionGen > 0 and (ts.judgedGen == ts.selectionGen)

  pure def runPostHocJudge(ts: TaintState): TaintState =
    if (canRunJudge(ts)) {
      {
        ...ts,
        judgedGen: ts.selectionGen,
        judgedScoreTaint: joinTaint(ts.rawDatasetHasRubric, ts.rolloutEvidenceTaint),
      }
    } else {
      ts
    }

  // Answer-free invariants.
  pure def answerFreeEvidenceInv(ts: TaintState): bool =
    ts.stagedSourceTaint == Clean
      and ts.refinementContextTaint == Clean
      and ts.selectionContextTaint == Clean
      and ts.reflectionContextTaint == Clean
      and ts.libraryTaint == Clean

  // A grade for the current selection generation exists ONLY if that selection completed ok (fix #45).
  pure def judgeAfterSelectionInv(ts: TaintState): bool =
    hasCurrentGrade(ts) implies (ts.selectionDone and ts.selectionOk)

  pure def refinementIgnoresScoresInv(ts: TaintState): bool =
    not(ts.scoresReadByRefinement)

  pure def answerFreeAllInv(ts: TaintState): bool =
    answerFreeEvidenceInv(ts)
      and judgeAfterSelectionInv(ts)
      and refinementIgnoresScoresInv(ts)
}
