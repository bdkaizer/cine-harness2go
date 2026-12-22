// -*- mode: Bluespec; -*-
// Append-only budget ledger specification and canonical label sequences (ledger.py).
module ledger {
  import types.* from "./types"

  pure def expectedRollouts(k: int): int = 4 * k
  pure def expectedSessions(k: int): int = 3 * k

  pure def emptyLedger: List[LedgerEntry] = List()

  pure def appendRollout(led: List[LedgerEntry], lbl: Label): List[LedgerEntry] =
    led.append({ kind: KindRollout, label: lbl, attempts: 1 })

  pure def appendSession(led: List[LedgerEntry], lbl: Label, att: int): List[LedgerEntry] =
    led.append({ kind: KindSession, label: lbl, attempts: att })

  pure def rolloutLabels(led: List[LedgerEntry]): List[Label] =
    led.foldl(List(), (acc, e) =>
      match e.kind {
        | KindRollout => acc.append(e.label)
        | KindSession => acc
      }
    )

  pure def sessionLabels(led: List[LedgerEntry]): List[Label] =
    led.foldl(List(), (acc, e) =>
      match e.kind {
        | KindRollout => acc
        | KindSession => acc.append(e.label)
      }
    )

  pure def sessionAttemptTotal(led: List[LedgerEntry]): int =
    led.foldl(0, (acc, e) =>
      match e.kind {
        | KindRollout => acc
        | KindSession => acc + e.attempts
      }
    )

  // True iff every element in xs is distinct.
  pure def listNoDup(xs: List[Label]): bool =
    val seenAndOk = xs.foldl({ seen: Set(), ok: true }, (st, x) =>
      if (st.seen.contains(x)) {
        { seen: st.seen, ok: false }
      } else {
        { seen: st.seen.union(Set(x)), ok: st.ok }
      }
    )
    seenAndOk.ok

  // Exact predicate corresponding to Ledger.assert_identity() in ledger.py:89-113:
  // checks duplicate labels within rollouts and within sessions first, then R=4k and P=3k.
  pure def assertIdentity(led: List[LedgerEntry], k: int): bool =
    val rLabels = rolloutLabels(led)
    val sLabels = sessionLabels(led)
    listNoDup(rLabels)
      and listNoDup(sLabels)
      and rLabels.length() == expectedRollouts(k)
      and sLabels.length() == expectedSessions(k)

  // Canonical rollout sequence for parallel ("agg") mode at budget k:
  // base1..basek, inv1, dom1, ..., invk, domk, agg1..aggk
  pure def canonicalAggRollouts(k: int): List[Label] =
    val bases = 1.to(k).fold(List(), (acc, i) => acc.append(LBase(i)))
    val cands = 1.to(k).fold(bases, (acc, i) => acc.append(LInv(i)).append(LDom(i)))
    1.to(k).fold(cands, (acc, i) => acc.append(LAgg(i)))

  // Canonical session sequence for parallel ("agg") mode at budget k:
  // inv1, dom1, ..., invk, domk, agg1..aggk
  pure def canonicalAggSessions(k: int): List[Label] =
    val cands = 1.to(k).fold(List(), (acc, i) => acc.append(LInv(i)).append(LDom(i)))
    1.to(k).fold(cands, (acc, i) => acc.append(LAgg(i)))

  // Canonical rollout sequence for sequential ("seq") mode at budget k:
  // base1..basek, inv1, dom1, c1, ..., invk, domk, ck
  pure def canonicalSeqRollouts(k: int): List[Label] =
    val bases = 1.to(k).fold(List(), (acc, i) => acc.append(LBase(i)))
    1.to(k).fold(bases, (acc, t) => acc.append(LInv(t)).append(LDom(t)).append(LC(t)))

  // Canonical session sequence for sequential ("seq") mode at budget k:
  // inv1, dom1, c1, ..., invk, domk, ck
  pure def canonicalSeqSessions(k: int): List[Label] =
    1.to(k).fold(List(), (acc, t) => acc.append(LInv(t)).append(LDom(t)).append(LC(t)))
}
