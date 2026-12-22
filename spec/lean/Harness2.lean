/-
  Harness2: Root Lean 4 formal verification module exporting all Phase 0 pure theorems
  and auditing their foundational axiom dependencies.
-/
import Harness2.Labels
import Harness2.Budget
import Harness2.Tree
import Harness2.AnonIds

-- Axiom audit: every exported Phase 0 theorem must depend only on standard Lean axioms
-- (or none at all — constructive proofs print `'...' does not depend on any axioms`).
#print axioms Harness2.agg_R
#print axioms Harness2.agg_P
#print axioms Harness2.seq_R
#print axioms Harness2.seq_P
#print axioms Harness2.agg_nodup
#print axioms Harness2.seq_nodup
#print axioms Harness2.attempts_not_counted
#print axioms Harness2.apply_nil
#print axioms Harness2.untouched_inherited
#print axioms Harness2.stage_deterministic
#print axioms Harness2.fallback_identity
#print axioms Harness2.retry_sees_rejected
#print axioms Harness2.safe_preserved
#print axioms Harness2.cap_preserved
#print axioms Harness2.anonId_injective
#print axioms Harness2.anonId_surj_nonempty_upper
#print axioms Harness2.assignIds_bij
#print axioms Harness2.fallback_in_pool
