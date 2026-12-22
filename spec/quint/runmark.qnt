// -*- mode: Bluespec; -*-
// Crash/resume and .adapt_complete marker soundness (runmark.py & schedule.py:_resume).
module runmark {
  pure val MARK_VERSION: int = 1

  type Marker = {
    present: bool,
    version: int,
    harnessFp: int,
    inputsFp: int,
  }

  type RunSlot = {
    marker: Marker,
    liveHarnessFp: int,
    liveInputsFp: int,
    artifactPresent: bool,
    inFlightCrash: bool,     // True if run crashed before atomic mark_complete
    lastReuseDecision: bool, // Result of most recent isComplete / _resume check
  }

  pure def emptyMarker: Marker = {
    present: false,
    version: 0,
    harnessFp: -1,
    inputsFp: -1,
  }

  pure def initRunSlot(hFp: int, inFp: int): RunSlot = {
    marker: emptyMarker,
    liveHarnessFp: hFp,
    liveInputsFp: inFp,
    artifactPresent: false,
    inFlightCrash: false,
    lastReuseDecision: false,
  }

  // Exact reuse predicate matching runmark.is_complete + schedule._resume artifact check.
  pure def canReuseSlot(slot: RunSlot): bool =
    slot.marker.present
      and slot.marker.version == MARK_VERSION
      and slot.marker.harnessFp == slot.liveHarnessFp
      and slot.marker.inputsFp == slot.liveInputsFp
      and slot.artifactPresent
      and not(slot.inFlightCrash)

  // Atomic completion writes marker via tmp + rename only after artifact is written.
  pure def markSlotComplete(slot: RunSlot): RunSlot = {
    ...slot,
    artifactPresent: true,
    inFlightCrash: false,
    marker: {
      present: true,
      version: MARK_VERSION,
      harnessFp: slot.liveHarnessFp,
      inputsFp: slot.liveInputsFp,
    },
  }

  // Crash or wall-timeout mid-rollout leaves artifact partial and marker unwritten/cleared.
  pure def crashSlotMidRun(slot: RunSlot): RunSlot = {
    ...slot,
    marker: emptyMarker,
    inFlightCrash: true,
    lastReuseDecision: false,
  }

  // External perturbations / tampering scenarios tested by test_workflow.py & test_task_input_identity.py.
  pure def tamperSlotHarness(slot: RunSlot, newHarnessFp: int): RunSlot = {
    ...slot,
    liveHarnessFp: newHarnessFp,
    lastReuseDecision: false,
  }

  pure def changeSlotInputs(slot: RunSlot, newInputsFp: int): RunSlot = {
    ...slot,
    liveInputsFp: newInputsFp,
    lastReuseDecision: false,
  }

  pure def deleteSlotArtifact(slot: RunSlot): RunSlot = {
    ...slot,
    artifactPresent: false,
    lastReuseDecision: false,
  }

  pure def corruptSlotVersion(slot: RunSlot, badVersion: int): RunSlot = {
    ...slot,
    marker: { ...slot.marker, version: badVersion },
    lastReuseDecision: false,
  }

  pure def probeSlotReuse(slot: RunSlot): RunSlot = {
    ...slot,
    lastReuseDecision: canReuseSlot(slot),
  }

  // Soundness invariants.
  pure def resumeSoundInv(slot: RunSlot): bool =
    slot.lastReuseDecision implies (
      slot.marker.present
        and slot.marker.version == MARK_VERSION
        and slot.marker.harnessFp == slot.liveHarnessFp
        and slot.marker.inputsFp == slot.liveInputsFp
        and slot.artifactPresent
    )

  pure def noPartialReuseInv(slot: RunSlot): bool =
    slot.inFlightCrash implies not(canReuseSlot(slot))

  pure def runmarkAllInv(slot: RunSlot): bool =
    resumeSoundInv(slot) and noPartialReuseInv(slot)
}
